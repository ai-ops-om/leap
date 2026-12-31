package gateway

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/caddyserver/caddy/v2/caddyconfig/httpcaddyfile"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"go.uber.org/zap"
)

//go:embed redirect.html
var redirectPage string

func init() {
	caddy.RegisterModule(Handler{})
	httpcaddyfile.RegisterHandlerDirective("gateway", func(h httpcaddyfile.Helper) (caddyhttp.MiddlewareHandler, error) {
		var handler Handler
		return &handler, handler.UnmarshalCaddyfile(h.Dispenser)
	})
	httpcaddyfile.RegisterDirectiveOrder("gateway", "before", "respond")
}

type Handler struct{ app *App }

func (Handler) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{ID: "http.handlers.gateway", New: func() caddy.Module { return new(Handler) }}
}

func (h *Handler) Provision(ctx caddy.Context) error {
	a, err := ctx.App("gateway")
	if err != nil {
		return err
	}
	h.app = a.(*App)
	if srv, ok := ctx.Value(caddyhttp.ServerCtxKey).(*caddyhttp.Server); ok && h.app.Local {
		h.app.trackConnections(srv)
	}
	return nil
}

func (h *Handler) UnmarshalCaddyfile(d *caddyfile.Dispenser) error {
	d.Next()
	if d.NextArg() || d.NextBlock(0) {
		return d.ArgErr()
	}
	return nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request, _ caddyhttp.Handler) error {
	h.app.requests.Add(1)
	if h.app.Local {
		r = r.WithContext(context.WithValue(r.Context(), localSnapshotKey{}, h.app.local.Load()))
	}
	switch {
	case r.URL.Path == "/_gateway/challenge":
		h.entryChallenge(w, r)
	case r.URL.Path == "/_gateway/targets":
		h.entryTargets(w, r)
	case r.URL.Path == "/_gateway/sw.js":
		h.offlineWorker(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/check":
		h.check(w, r)
	case (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.URL.Path == "/livez":
		writeText(w, http.StatusOK, "ok")
	case (r.Method == http.MethodGet || r.Method == http.MethodHead) && (r.URL.Path == "/health" || r.URL.Path == "/readyz"):
		ctx, cancel := h.app.requestContext(r.Context())
		defer cancel()
		if err := h.app.ping(ctx); err != nil {
			h.app.logger.Error("redis down", zap.Error(err))
			writeText(w, http.StatusServiceUnavailable, "redis down")
		} else {
			writeText(w, http.StatusOK, "ok")
		}
	case r.Method == http.MethodPost && r.URL.Path == "/log_fail":
		h.logFail(w, r)
	default:
		h.redirect(w, r)
	}
	return nil
}

func (h *Handler) check(w http.ResponseWriter, r *http.Request) {
	domain := r.URL.Query().Get("domain")
	if domain == "" {
		writeText(w, http.StatusBadRequest, "no domain")
		return
	}
	allowed, err := h.app.allowed(r.Context(), domain)
	if err != nil {
		h.app.logger.Error("redis error", zap.Error(err))
		writeText(w, http.StatusInternalServerError, "service error")
	} else if allowed {
		writeText(w, http.StatusOK, "yes")
	} else {
		writeText(w, http.StatusForbidden, "no")
	}
}

func (h *Handler) redirect(w http.ResponseWriter, r *http.Request) {
	host := r.Host
	site, raw, err := h.app.mappingForHost(r.Context(), host)
	if errors.Is(err, errMissing) {
		writeText(w, http.StatusNotFound, fmt.Sprintf("<h1>Default for %s</h1>", host))
		return
	}
	if err != nil {
		h.app.logger.Error("redis error", zap.Error(err))
		writeText(w, http.StatusInternalServerError, "service error")
		return
	}
	if r.Method == http.MethodGet && r.URL.Path != "/favicon.ico" && r.URL.Path != "/robots.txt" {
		h.app.count(r.Context(), site, "", nil)
	}
	// Cooperative crawlers should neither index entry pages nor follow targets.
	// Set this before the cache lookup so cached and custom pages share the rule.
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Header().Set("X-Gateway-Entry", "1")
	options := h.app.probeOptions()
	optionJSON, _ := json.Marshal(options)
	key := fmt.Sprintf("%x", sha256.Sum256(append([]byte(raw), optionJSON...)))
	if cached, ok := h.app.pages.get(key); ok {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(200)
		_, _ = io.WriteString(w, cached.raw)
		return
	}
	_, ignored, err := h.app.targets(r.Context(), site, raw)
	if err != nil {
		h.app.invalidMappings.Add(1)
		h.app.logger.Error("invalid domain mapping", zap.String("domain", host), zap.Error(err))
		writeText(w, http.StatusInternalServerError, "service error")
		return
	}
	if ignored > 0 {
		h.app.invalidMappings.Add(uint64(ignored))
		h.app.logger.Warn("invalid or duplicate targets skipped", zap.String("domain", host), zap.Int("ignored", ignored))
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	// Candidate addresses are released only by the proof-checked batch API.
	// Retain the empty marker for the custom-template editing contract.
	body := h.app.renderRedirectPage("[]", string(optionJSON))
	if h.app.pages.enabled() && len(body) <= 64<<10 {
		h.app.pages.put(mapping{host: key, raw: body, exists: true, hasValue: true}, h.app.pages.epoch())
	}
	_, _ = io.WriteString(w, body)
}

func parseURLs(raw string) ([]string, error) {
	urls, _, err := parseTargets(raw)
	return urls, err
}

func parseTargets(raw string) ([]string, int, error) {
	raw = strings.TrimSpace(raw)
	urls := []string{}
	if raw == "" {
		return urls, 0, nil
	}
	if strings.HasPrefix(raw, "[") {
		if err := json.Unmarshal([]byte(raw), &urls); err != nil {
			return nil, 0, fmt.Errorf("expected URL string array")
		}
	} else {
		urls = append(urls, raw)
	}
	valid := []string{}
	seen := map[string]bool{}
	ignored := 0
	for _, target := range urls {
		target = strings.TrimSpace(target)
		u, err := url.Parse(target)
		if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
			ignored++
			continue
		}
		if seen[target] {
			ignored++
			continue
		}
		seen[target] = true
		valid = append(valid, target)
	}
	if len(urls) > 0 && len(valid) == 0 {
		return nil, ignored, fmt.Errorf("no valid HTTP/HTTPS targets")
	}
	return valid, ignored, nil
}

func (h *Handler) logFail(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var info struct {
		Domain     string   `json:"domain"`
		FailedURLs []string `json:"failed_urls"`
	}
	decoder := json.NewDecoder(r.Body)
	err := decoder.Decode(&info)
	if err == nil {
		var extra any
		extraErr := decoder.Decode(&extra)
		if extraErr != io.EOF {
			if extraErr != nil {
				err = extraErr
			} else {
				err = fmt.Errorf("expected a single JSON value")
			}
		}
	}
	if err != nil {
		h.app.reportsRejected.Add(1)
		var tooLarge *http.MaxBytesError
		status := http.StatusBadRequest
		if errors.As(err, &tooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		writeJSON(w, status, map[string]string{"error": "参数错误"})
		return
	}
	if info.Domain != r.Host || len(info.Domain) > 253 || len(info.FailedURLs) == 0 || len(info.FailedURLs) > 100 {
		h.app.reportsRejected.Add(1)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "参数错误"})
		return
	}
	site, raw, err := h.app.mappingForHost(r.Context(), r.Host)
	if err != nil {
		h.app.reportsRejected.Add(1)
		writeJSON(w, 400, map[string]string{"error": "unknown report domain"})
		return
	}
	targets, _, err := h.app.targets(r.Context(), site, raw)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid domain mapping"})
		return
	}
	allowed := map[string]bool{}
	for _, target := range targets {
		allowed[target] = true
	}
	needsFallback := false
	for _, target := range info.FailedURLs {
		if !allowed[target] {
			needsFallback = true
			break
		}
	}
	if needsFallback {
		fallback, _, err := h.app.fallbackTargets(r.Context(), r.Host)
		if err != nil {
			writeJSON(w, 503, map[string]string{"error": "fallback mapping unavailable"})
			return
		}
		for _, target := range fallback {
			allowed[target] = true
		}
	}
	for _, target := range info.FailedURLs {
		if !allowed[target] {
			h.app.reportsRejected.Add(1)
			writeJSON(w, 400, map[string]string{"error": "reported target does not belong to this domain"})
			return
		}
	}
	unique := []string{}
	for _, target := range info.FailedURLs {
		if h.app.reports.accept(r.Host, remoteIP(r), target, time.Now()) {
			unique = append(unique, target)
		} else {
			h.app.reportsDeduped.Add(1)
		}
	}
	// The report remains client-supplied telemetry, not proof of target health.
	if len(unique) > 0 {
		h.app.count(r.Context(), site, remoteIP(r), unique)
		h.app.logger.Warn("URL不可用", zap.String("domain", r.Host), zap.Strings("failed_url", unique), zap.String("ip", remoteIP(r)))
	}
	writeJSON(w, http.StatusOK, map[string]string{"msg": "ok"})
}

type reportDeduper struct {
	mu   sync.Mutex
	seen map[[32]byte]time.Time
}

func (d *reportDeduper) accept(host, ip, target string, now time.Time) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.seen == nil {
		d.seen = map[[32]byte]time.Time{}
	}
	key := sha256.Sum256([]byte(host + "\x00" + ip + "\x00" + target))
	if expiry, ok := d.seen[key]; ok && now.Before(expiry) {
		return false
	}
	if len(d.seen) >= 4096 {
		for k, expiry := range d.seen {
			if !now.Before(expiry) {
				delete(d.seen, k)
			}
		}
		if len(d.seen) >= 4096 {
			for k := range d.seen {
				delete(d.seen, k)
				break
			}
		}
	}
	d.seen[key] = now.Add(30 * time.Second)
	return true
}

func (a *App) probeOptions() map[string]any {
	parallel := a.ProbeParallelism
	if parallel == 0 {
		parallel = 1
	}
	timeout := time.Duration(a.ProbeTimeout)
	if timeout == 0 {
		timeout = 5 * time.Second
	}
	delay := time.Second
	if a.RedirectDelay != nil {
		delay = time.Duration(*a.RedirectDelay)
	}
	mode := a.ProbeMode
	if mode == "" {
		mode = "reachability"
	}
	method := a.ProbeMethod
	if method == "" {
		method = "HEAD"
	}
	return map[string]any{"parallelism": parallel, "timeout": timeout.Milliseconds(), "budget": time.Duration(a.ProbeBudget).Milliseconds(), "redirectDelay": delay.Milliseconds(), "mode": mode, "method": method,
		"entry": map[string]string{"challenge": "/_gateway/challenge", "targets": "/_gateway/targets"}}
}

func writeText(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, message)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

var (
	_ caddy.Provisioner           = (*Handler)(nil)
	_ caddyfile.Unmarshaler       = (*Handler)(nil)
	_ caddyhttp.MiddlewareHandler = (*Handler)(nil)
)
