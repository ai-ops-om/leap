package gateway

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const entryLifetime = 90 * time.Second
const entryCapacity = 8192

// The fallback key survives Caddy configuration reloads, but not process restarts.
// Load-balanced nodes must set the same dedicated entry_secret (or environment
// GATEWAY_ENTRY_SECRET). Never derive this key from Redis credentials.
var entryProcessKey = sync.OnceValue(func() []byte {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	return key
})

type entryWindow struct {
	until int64
	count int
}

type entryAccess struct {
	once    sync.Once
	err     error
	key     []byte
	mu      sync.Mutex
	used    map[[32]byte]int64
	windows map[[32]byte]entryWindow
}

type entryTicket struct {
	Fallback bool   `json:"fallback,omitempty"`
	Kind     string `json:"kind"`
	Host     string `json:"host"`
	Client   string `json:"client"`
	Nonce    string `json:"nonce"`
	Expires  int64  `json:"expires"`
	Bits     int    `json:"bits"`
	Size     int    `json:"size"`
	Offset   int    `json:"offset"`
	Revision string `json:"revision"`
}

func (a *App) initEntry() error {
	a.entry.once.Do(func() {
		secret := a.EntrySecret
		if secret == "" {
			secret = os.Getenv("GATEWAY_ENTRY_SECRET")
		}
		if secret != "" && len(secret) < 32 {
			a.entry.err = fmt.Errorf("gateway: entry_secret must contain at least 32 bytes")
			return
		}
		if a.EntryDifficulty != 0 && (a.EntryDifficulty < 12 || a.EntryDifficulty > 20) {
			a.entry.err = fmt.Errorf("gateway: entry_difficulty must be between 12 and 20")
			return
		}
		if a.EntryBatchSize < 0 || a.EntryBatchSize > 8 {
			a.entry.err = fmt.Errorf("gateway: entry_batch_size must be between 1 and 8")
			return
		}
		if secret == "" {
			a.entry.key = entryProcessKey()
		} else {
			key := sha256.Sum256([]byte(secret))
			a.entry.key = key[:]
		}
		a.entry.used = make(map[[32]byte]int64)
		a.entry.windows = make(map[[32]byte]entryWindow)
	})
	return a.entry.err
}

func entryClient(r *http.Request) string {
	for _, cookie := range r.CookiesNamed("gateway_entry") {
		if value, err := hex.DecodeString(cookie.Value); err == nil && len(value) == 16 {
			hash := sha256.Sum256([]byte(cookie.Value + "\x00" + r.UserAgent()))
			return hex.EncodeToString(hash[:])
		}
	}
	return ""
}

func ensureEntryClient(w http.ResponseWriter, r *http.Request) {
	value := ""
	for _, cookie := range r.CookiesNamed("gateway_entry") {
		if decoded, err := hex.DecodeString(cookie.Value); err == nil && len(decoded) == 16 {
			value = cookie.Value
			break
		}
	}
	if value == "" {
		nonce := make([]byte, 16)
		_, _ = rand.Read(nonce)
		value = hex.EncodeToString(nonce)
		r.AddCookie(&http.Cookie{Name: "gateway_entry", Value: value})
	}
	// Host-only and HttpOnly; use the validated browser Origin to handle TLS
	// termination without trusting arbitrary forwarding headers or proxy IPs.
	http.SetCookie(w, &http.Cookie{Name: "gateway_entry", Value: value, Path: "/_gateway/", MaxAge: 600,
		HttpOnly: true, Secure: strings.HasPrefix(r.Header.Get("Origin"), "https://"), SameSite: http.SameSiteStrictMode})
}

func (a *App) signEntry(ticket entryTicket) string {
	payload, _ := json.Marshal(ticket)
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, a.entry.key)
	_, _ = mac.Write([]byte(encoded))
	return encoded + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (a *App) readEntry(token, kind string, r *http.Request, now time.Time) (entryTicket, bool) {
	var ticket entryTicket
	if len(token) > 2048 {
		return ticket, false
	}
	encoded, signature, ok := strings.Cut(token, ".")
	if !ok {
		return ticket, false
	}
	provided, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil {
		return ticket, false
	}
	mac := hmac.New(sha256.New, a.entry.key)
	_, _ = mac.Write([]byte(encoded))
	if !hmac.Equal(provided, mac.Sum(nil)) {
		return ticket, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || json.Unmarshal(payload, &ticket) != nil {
		return ticket, false
	}
	client := entryClient(r)
	return ticket, client != "" && ticket.Kind == kind && ticket.Host == r.Host && ticket.Client == client &&
		ticket.Expires > now.Unix() && ticket.Expires <= now.Add(entryLifetime).Unix() &&
		ticket.Offset >= 0 && ticket.Bits >= 12 && ticket.Bits <= 20 && ticket.Size >= 1 && ticket.Size <= 8 && len(ticket.Nonce) == 32
}

func (e *entryAccess) allow(r *http.Request, now time.Time) bool {
	key := sha256.Sum256([]byte(r.Host + "\x00" + remoteIP(r)))
	e.mu.Lock()
	defer e.mu.Unlock()
	window := e.windows[key]
	if window.until <= now.Unix() {
		if len(e.windows) >= entryCapacity {
			for k, w := range e.windows {
				if w.until <= now.Unix() {
					delete(e.windows, k)
				}
			}
			if _, exists := e.windows[key]; !exists && len(e.windows) >= entryCapacity {
				return false
			}
		}
		window = entryWindow{until: now.Add(time.Minute).Unix()}
	}
	if window.count >= 20 {
		return false
	}
	window.count++
	e.windows[key] = window
	return true
}

func (e *entryAccess) consume(token string, expires int64, now time.Time) bool {
	key := sha256.Sum256([]byte(token))
	e.mu.Lock()
	defer e.mu.Unlock()
	if until, exists := e.used[key]; exists && until > now.Unix() {
		return false
	}
	if len(e.used) >= entryCapacity {
		for k, until := range e.used {
			if until <= now.Unix() {
				delete(e.used, k)
			}
		}
		if len(e.used) >= entryCapacity {
			return false
		}
	}
	e.used[key] = expires
	return true
}

// These checks restrict browser cross-origin use; they are not human verification.
func (h *Handler) entryRequest(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeJSON(w, 405, map[string]string{"error": "method not allowed"})
		return false
	}
	origin, err := url.Parse(r.Header.Get("Origin"))
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || origin == nil || origin.User != nil || origin.Opaque != "" ||
		(origin.Scheme != "https" && origin.Scheme != "http") || !strings.EqualFold(origin.Host, r.Host) || origin.Path != "" || origin.RawQuery != "" || origin.Fragment != "" ||
		(r.Header.Get("Sec-Fetch-Site") != "" && r.Header.Get("Sec-Fetch-Site") != "same-origin") || mediaType != "application/json" {
		writeJSON(w, 403, map[string]string{"error": "same-origin JSON request required"})
		return false
	}
	if h.app.initEntry() != nil {
		writeJSON(w, 503, map[string]string{"error": "entry unavailable"})
		return false
	}
	if !h.app.entry.allow(r, time.Now()) {
		w.Header().Set("Retry-After", "60")
		writeJSON(w, 429, map[string]string{"error": "too many entry requests"})
		return false
	}
	return true
}

func decodeEntry(w http.ResponseWriter, r *http.Request, value any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid entry request"})
		return false
	}
	if decoder.Decode(new(any)) != io.EOF {
		writeJSON(w, 400, map[string]string{"error": "invalid entry request"})
		return false
	}
	return true
}

func (h *Handler) entryMapping(w http.ResponseWriter, r *http.Request, fallback ...bool) ([]string, string, bool) {
	site, raw, err := h.app.mappingForHost(r.Context(), r.Host)
	if err != nil {
		if errors.Is(err, errMissing) {
			writeJSON(w, 404, map[string]string{"error": "entry not found"})
			return nil, "", false
		}
		writeJSON(w, 503, map[string]string{"error": "entry mapping unavailable"})
		return nil, "", false
	}
	if v := h.app.route(r.Context(), site); v != nil && v.raw == raw && (len(fallback) == 0 || !fallback[0]) {
		return v.targets, v.revision, true
	}
	urls, _, err := h.app.targets(r.Context(), site, raw)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "invalid entry mapping"})
		return nil, "", false
	}
	if len(fallback) > 0 && fallback[0] {
		var revision string
		urls, revision, err = h.app.fallbackTargets(r.Context(), r.Host)
		if err != nil {
			writeJSON(w, 503, map[string]string{"error": "fallback mapping unavailable"})
			return nil, "", false
		}
		base := sha256.Sum256([]byte(raw))
		raw = hex.EncodeToString(base[:]) + "\x00fallback\x00" + revision
	}
	hash := sha256.Sum256([]byte(raw))
	return urls, hex.EncodeToString(hash[:]), true
}

func (h *Handler) entryChallenge(w http.ResponseWriter, r *http.Request) {
	if !h.entryRequest(w, r) {
		return
	}
	var request struct {
		Cursor string `json:"cursor"`
	}
	if !decodeEntry(w, r, &request) {
		return
	}
	ensureEntryClient(w, r)
	now := time.Now()
	offset := 0
	var cursor entryTicket
	if request.Cursor != "" {
		var valid bool
		cursor, valid = h.app.readEntry(request.Cursor, "cursor", r, now)
		if !valid {
			writeJSON(w, 403, map[string]string{"error": "invalid cursor"})
			return
		}
		offset = cursor.Offset
	}
	urls, revision, ok := h.entryMapping(w, r, cursor.Fallback)
	if !ok {
		return
	}
	if request.Cursor != "" && (cursor.Revision != revision || offset > len(urls) || offset == len(urls) && len(urls) > 0) {
		writeJSON(w, 409, map[string]string{"error": "entry mapping changed"})
		return
	}
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce)
	bits := h.app.EntryDifficulty
	if bits == 0 {
		bits = 16
	}
	size := h.app.EntryBatchSize
	if size == 0 {
		size = 3
	}
	ticket := entryTicket{Kind: "work", Host: r.Host, Client: entryClient(r), Nonce: hex.EncodeToString(nonce),
		Expires: now.Add(entryLifetime).Unix(), Bits: bits, Size: size, Offset: offset, Revision: revision, Fallback: cursor.Fallback}
	writeJSON(w, 200, map[string]any{"token": h.app.signEntry(ticket), "nonce": ticket.Nonce, "bits": bits, "expires": ticket.Expires})
}

func entryProof(nonce string, solution uint64, bits int) bool {
	if bits < 12 || bits > 20 || solution > 1<<32-1 {
		return false
	}
	hash := sha256.Sum256([]byte(nonce + ":" + strconv.FormatUint(solution, 10)))
	for i := 0; i < bits/8; i++ {
		if hash[i] != 0 {
			return false
		}
	}
	remaining := bits % 8
	return remaining == 0 || hash[bits/8]>>(8-remaining) == 0
}

func (h *Handler) entryTargets(w http.ResponseWriter, r *http.Request) {
	if !h.entryRequest(w, r) {
		return
	}
	var request struct {
		Token    string `json:"token"`
		Solution uint64 `json:"solution"`
	}
	if !decodeEntry(w, r, &request) {
		return
	}
	now := time.Now()
	ticket, valid := h.app.readEntry(request.Token, "work", r, now)
	if !valid || !entryProof(ticket.Nonce, request.Solution, ticket.Bits) {
		writeJSON(w, 403, map[string]string{"error": "invalid or expired proof"})
		return
	}
	urls, revision, ok := h.entryMapping(w, r, ticket.Fallback)
	if !ok {
		return
	}
	if ticket.Revision != revision || ticket.Offset > len(urls) {
		writeJSON(w, 409, map[string]string{"error": "entry mapping changed"})
		return
	}
	if !h.app.entry.consume(request.Token, ticket.Expires, now) {
		writeJSON(w, 409, map[string]string{"error": "proof already used or entry busy"})
		return
	}
	isFallback := ticket.Fallback
	end := min(ticket.Offset+ticket.Size, len(urls))
	selected := urls[ticket.Offset:end]
	next := ""
	if end < len(urls) {
		ticket.Kind, ticket.Offset, ticket.Expires = "cursor", end, now.Add(entryLifetime).Unix()
		next = h.app.signEntry(ticket)
	}

	if end == len(urls) && !ticket.Fallback {
		fallback, revision, err := h.app.fallbackTargets(r.Context(), r.Host)
		if err == nil && len(fallback) > 0 {
			hash := sha256.Sum256([]byte(ticket.Revision + "\x00fallback\x00" + revision))
			ticket.Kind = "cursor"
			ticket.Offset = 0
			ticket.Fallback = true
			ticket.Revision = hex.EncodeToString(hash[:])
			ticket.Expires = now.Add(entryLifetime).Unix()
			next = h.app.signEntry(ticket)
		}
	}
	writeJSON(w, 200, map[string]any{"urls": selected, "next": next, "fallback": isFallback, "options": h.app.probeOptions()})
}
