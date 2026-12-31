package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddytls"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"github.com/ai-ops-om/leap/gateway/internal/redisstore"
)

func testApp(t *testing.T) (*App, *miniredis.Miniredis) {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1, ContextTimeoutEnabled: true})
	t.Cleanup(func() { _ = client.Close() })
	return &App{client: redisstore.Client{Client: client, Missing: errMissing}, DomainMap: "domain_map", Timeout: caddy.Duration(time.Second), logger: zap.NewNop()}, server
}

func serve(t *testing.T, h *Handler, method, path, host, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Host = host
	w := httptest.NewRecorder()
	if err := h.ServeHTTP(w, r, nil); err != nil {
		t.Fatal(err)
	}
	return w
}

func TestDomainRoutingAndPermission(t *testing.T) {
	a, server := testApp(t)
	server.HSet("domain_map", "example.com", `["https://a.example/","https://b.example/"]`)
	h := &Handler{app: a}
	for _, tc := range []struct {
		method, path, host, body string
		status                   int
	}{
		{"GET", "/check?domain=example.com", "localhost", "", 200},
		{"GET", "/check?domain=missing.example", "localhost", "", 403},
		{"GET", "/check", "localhost", "", 400},
		{"GET", "/check?domain=bad%2Fname", "localhost", "", 403},
		{"GET", "/health", "localhost", "", 200},
		{"GET", "/arbitrary/path?q=1", "example.com", "", 200},
		{"GET", "/", "EXAMPLE.COM.:443", "", 404},
		{"GET", "/", "missing.example", "", 404},
		{"POST", "/log_fail", "example.com", `{"domain":"example.com","failed_urls":["https://a.example/"]}`, 200},
		{"POST", "/log_fail", "example.com", `{`, 400},
		{"POST", "/log_fail", "example.com", `{} {}`, 400},
		{"POST", "/log_fail", "example.com", `{"domain":"` + strings.Repeat("x", 65<<10) + `"}`, 413},
	} {
		w := serve(t, h, tc.method, tc.path, tc.host, tc.body)
		if w.Code != tc.status {
			t.Errorf("%s %s %s: got %d want %d: %s", tc.method, tc.path, tc.host, w.Code, tc.status, w.Body.String())
		}
	}
	p := &Permission{app: a}
	if err := p.CertificateAllowed(context.Background(), "example.com"); err != nil {
		t.Fatal(err)
	}
	if err := p.CertificateAllowed(context.Background(), "missing.example"); !errors.Is(err, caddytls.ErrPermissionDenied) {
		t.Fatalf("unlisted domain allowed: %v", err)
	}
	server.HDel("domain_map", "example.com")
	if w := serve(t, h, "GET", "/", "example.com", ""); w.Code != 404 {
		t.Fatalf("removed domain still routes: %d", w.Code)
	}
	if err := p.CertificateAllowed(context.Background(), "example.com"); !errors.Is(err, caddytls.ErrPermissionDenied) {
		t.Fatalf("removed domain allowed: %v", err)
	}
}

func TestRedisFailureFailsClosed(t *testing.T) {
	a, server := testApp(t)
	server.SetError("ERR unavailable")
	h := &Handler{app: a}
	for _, tc := range []struct {
		path   string
		status int
	}{{"/", 500}, {"/check?domain=example.com", 500}, {"/health", 503}} {
		if w := serve(t, h, "GET", tc.path, "example.com", ""); w.Code != tc.status {
			t.Errorf("%s: %d", tc.path, w.Code)
		}
	}
	if err := (&Permission{app: a}).CertificateAllowed(context.Background(), "example.com"); err == nil {
		t.Fatal("Redis failure must deny certificate permission")
	}
}

func TestExistingRedisLayoutIsReadOnly(t *testing.T) {
	a, server := testApp(t)
	server.HSet("domain_map", "MixedCase.example:8443", ` ["https://first.example/", "https://second.example/"] `)
	server.HSet("domain_map", "plain.example", "https://plain-target.example/")
	server.HSet("domain_map", "empty.example", "")
	if err := server.Set("unrelated-existing-key", "unchanged"); err != nil {
		t.Fatal(err)
	}
	before := server.Dump()
	h := &Handler{app: a}
	for _, domain := range []string{"MixedCase.example:8443", "plain.example", "empty.example"} {
		for _, path := range []string{"/", "/check?domain=" + domain} {
			w := serve(t, h, "GET", path, domain, "")
			if w.Code != 200 {
				t.Fatalf("legacy field %q %s: %d", domain, path, w.Code)
			}
		}
		if err := (&Permission{app: a}).CertificateAllowed(context.Background(), domain); err != nil {
			t.Fatal(err)
		}
	}
	serve(t, h, "GET", "/health", "localhost", "")
	serve(t, h, "POST", "/log_fail", "plain.example", `{"domain":"plain.example","failed_urls":["https://failed.example/"]}`)
	if after := server.Dump(); after != before {
		t.Fatalf("business requests modified Redis\nbefore: %s\nafter: %s", before, after)
	}
}

func TestURLMappingSafety(t *testing.T) {
	a, server := testApp(t)
	h := &Handler{app: a}
	target := "https://safe.example/?x=</script><script>alert(1)</script>"
	raw, _ := json.Marshal([]string{target})
	// Insert unescaped closing tags to exercise the read/render trust boundary.
	server.HSet("domain_map", "example.com", strings.NewReplacer(`\u003c`, "<", `\u003e`, ">", `\u0026`, "&").Replace(string(raw)))
	w := serve(t, h, "GET", "/", "example.com", "")
	if w.Code != 200 || strings.Count(w.Body.String(), "</script>") != 1 || strings.Contains(w.Body.String(), "<script>alert") {
		t.Fatalf("unsafe HTML: %s", w.Body.String())
	}
	for _, value := range []string{`["javascript:alert(1)"]`, `["/relative"]`, `[1]`, `[null]`, `["https://ok.example"] ; alert(1)`, `https://user:pass@host.example`} {
		if _, err := parseURLs(value); err == nil {
			t.Errorf("accepted invalid mapping: %s", value)
		}
	}
	for _, value := range []string{"", "[]", "https://ok.example/", ` ["https://ok.example/"] `} {
		if _, err := parseURLs(value); err != nil {
			t.Errorf("rejected mapping %q: %v", value, err)
		}
	}
}
