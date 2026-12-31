package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/caddyserver/caddy/v2/caddyconfig/httpcaddyfile"
)

type workReply struct {
	Token   string `json:"token"`
	Nonce   string `json:"nonce"`
	Bits    int    `json:"bits"`
	Expires int64  `json:"expires"`
}

type batchReply struct {
	URLs []string `json:"urls"`
	Next string   `json:"next"`
}

func entryCall(t *testing.T, app *App, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", path, strings.NewReader(string(encoded)))
	r.Host = "example.com"
	r.Header.Set("Origin", "https://example.com")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.AddCookie(&http.Cookie{Name: "gateway_entry", Value: strings.Repeat("a", 32)})
	w := httptest.NewRecorder()
	if err := (&Handler{app: app}).ServeHTTP(w, r, nil); err != nil {
		t.Fatal(err)
	}
	return w
}

func challengeFor(t *testing.T, app *App, cursor string) workReply {
	t.Helper()
	w := entryCall(t, app, "/_gateway/challenge", map[string]string{"cursor": cursor})
	var reply workReply
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Token == "" {
		t.Fatalf("challenge: status=%d body=%s", w.Code, w.Body.String())
	}
	return reply
}

func solveWork(t *testing.T, challenge workReply) uint64 {
	t.Helper()
	for i := uint64(0); i < 1<<25; i++ {
		if entryProof(challenge.Nonce, i, challenge.Bits) {
			return i
		}
	}
	t.Fatal("could not solve test puzzle")
	return 0
}

func TestEntryHTMLDoesNotReleaseTargetsAndVerifiedBatchesPreservePriority(t *testing.T) {
	app, redis := testApp(t)
	app.EntryDifficulty = 12
	redis.HSet("domain_map", "example.com", `["https://a.example/","https://b.example/","https://c.example/","https://d.example/"]`)
	before := redis.Dump()
	page := serve(t, &Handler{app: app}, "GET", "/", "example.com", "")
	if page.Code != 200 || strings.Contains(page.Body.String(), "a.example") || strings.Contains(page.Body.String(), "d.example") || !strings.Contains(page.Body.String(), `"challenge":"/_gateway/challenge"`) {
		t.Fatal("entry page released candidates or omitted API settings")
	}
	for _, method := range []string{"GET", "HEAD", "OPTIONS"} {
		if w := serve(t, &Handler{app: app}, method, "/_gateway/targets", "example.com", ""); w.Code != 405 || w.Header().Get("Allow") != "POST" {
			t.Fatalf("method %s was not rejected", method)
		}
	}
	if w := entryCall(t, app, "/_gateway/targets", map[string]any{"token": "", "solution": 0}); w.Code != 403 || strings.Contains(w.Body.String(), "a.example") {
		t.Fatal("unverified API request released targets")
	}
	work := challengeFor(t, app, "")
	w := entryCall(t, app, "/_gateway/targets", map[string]any{"token": work.Token, "solution": solveWork(t, work)})
	var batch batchReply
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &batch) != nil || len(batch.URLs) != 3 || batch.URLs[0] != "https://a.example/" || batch.URLs[2] != "https://c.example/" || batch.Next == "" {
		t.Fatalf("first batch: %s", w.Body.String())
	}
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("sensitive batch cache/CORS policy is incorrect")
	}
	work = challengeFor(t, app, batch.Next)
	w = entryCall(t, app, "/_gateway/targets", map[string]any{"token": work.Token, "solution": solveWork(t, work)})
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &batch) != nil || len(batch.URLs) != 1 || batch.URLs[0] != "https://d.example/" || batch.Next != "" {
		t.Fatalf("next batch: %s", w.Body.String())
	}
	if redis.Dump() != before {
		t.Fatal("entry verification changed business Redis")
	}
}

func TestEntryRejectsTamperingExpiryWrongClientAndWrongPurpose(t *testing.T) {
	app, redis := testApp(t)
	app.EntryDifficulty = 12
	redis.HSet("domain_map", "example.com", "https://a.example/")
	work := challengeFor(t, app, "")
	r := httptest.NewRequest("POST", "https://example.com/_gateway/targets", nil)
	r.AddCookie(&http.Cookie{Name: "gateway_entry", Value: strings.Repeat("a", 32)})
	ticket, ok := app.readEntry(work.Token, "work", r, time.Now())
	if !ok {
		t.Fatal("test challenge failed validation")
	}
	solution := solveWork(t, work)
	for _, change := range []struct {
		name   string
		mutate func(*entryTicket)
	}{
		{"expired", func(v *entryTicket) { v.Expires = time.Now().Add(-time.Second).Unix() }},
		{"future", func(v *entryTicket) { v.Expires = time.Now().Add(time.Hour).Unix() }},
		{"other_host", func(v *entryTicket) { v.Host = "other.example" }},
		{"other_client", func(v *entryTicket) { v.Client = "other-client" }},
		{"wrong_purpose", func(v *entryTicket) { v.Kind = "cursor" }},
	} {
		t.Run(change.name, func(t *testing.T) {
			copy := ticket
			change.mutate(&copy)
			w := entryCall(t, app, "/_gateway/targets", map[string]any{"token": app.signEntry(copy), "solution": solution})
			if w.Code != 403 {
				t.Fatalf("invalid ticket accepted: %s", w.Body.String())
			}
		})
	}
	parts := strings.Split(work.Token, ".")
	parts[0] = "e30" // replace signed payload with {}
	if w := entryCall(t, app, "/_gateway/targets", map[string]any{"token": strings.Join(parts, "."), "solution": solution}); w.Code != 403 {
		t.Fatal("tampered signature accepted")
	}
	wrong := solution + 1
	for entryProof(work.Nonce, wrong, work.Bits) {
		wrong++
	}
	if w := entryCall(t, app, "/_gateway/targets", map[string]any{"token": work.Token, "solution": wrong}); w.Code != 403 {
		t.Fatal("incorrect work accepted")
	}
	if w := entryCall(t, app, "/_gateway/targets", map[string]any{"token": work.Token, "solution": solution}); w.Code != 200 {
		t.Fatalf("invalid attempts consumed a valid ticket: %s", w.Body.String())
	}
	if w := entryCall(t, app, "/_gateway/targets", map[string]any{"token": work.Token, "solution": solution}); w.Code != 409 {
		t.Fatal("ticket replay accepted")
	}
}

func TestEntryProofCanOnlyBeConsumedOnceConcurrently(t *testing.T) {
	app, redis := testApp(t)
	app.EntryDifficulty = 12
	redis.HSet("domain_map", "example.com", "https://a.example/")
	work := challengeFor(t, app, "")
	solution := solveWork(t, work)
	var wg sync.WaitGroup
	statuses := make(chan int, 8)
	for i := 0; i < 8; i++ {
		wg.Go(func() {
			statuses <- entryCall(t, app, "/_gateway/targets", map[string]any{"token": work.Token, "solution": solution}).Code
		})
	}
	wg.Wait()
	close(statuses)
	success := 0
	for status := range statuses {
		if status == 200 {
			success++
		} else if status != 409 {
			t.Errorf("unexpected status %d", status)
		}
	}
	if success != 1 {
		t.Fatalf("ticket consumed %d times", success)
	}
}

func TestEntryEnforcesOriginPayloadLimitsAndRateLimit(t *testing.T) {
	app, redis := testApp(t)
	app.EntryDifficulty = 12
	redis.HSet("domain_map", "example.com", "https://a.example/")
	for _, origin := range []string{"", "null", "https://other.example", "https://example.com.evil", "https://example.com/path"} {
		r := httptest.NewRequest("POST", "/_gateway/challenge", strings.NewReader("{}"))
		r.Host = "example.com"
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		_ = (&Handler{app: app}).ServeHTTP(w, r, nil)
		if w.Code != 403 {
			t.Errorf("origin %q accepted", origin)
		}
	}
	for _, body := range []any{map[string]any{"unknown": true}, map[string]string{"cursor": strings.Repeat("x", 5000)}} {
		if w := entryCall(t, app, "/_gateway/challenge", body); w.Code != 400 {
			t.Fatal("invalid/oversized request accepted")
		}
	}
	for i := 0; i < 18; i++ {
		challengeFor(t, app, "")
	}
	w := entryCall(t, app, "/_gateway/challenge", map[string]string{})
	if w.Code != 429 || w.Header().Get("Retry-After") == "" || strings.Contains(w.Body.String(), "a.example") {
		t.Fatal("entry API rate limit did not close access")
	}
}

func TestEntryMappingUpdatesInvalidateOutstandingWork(t *testing.T) {
	app, redis := testApp(t)
	app.EntryDifficulty = 12
	redis.HSet("domain_map", "example.com", "https://a.example/")
	work := challengeFor(t, app, "")
	redis.HSet("domain_map", "example.com", "https://new.example/")
	w := entryCall(t, app, "/_gateway/targets", map[string]any{"token": work.Token, "solution": solveWork(t, work)})
	if w.Code != 409 || strings.Contains(w.Body.String(), "new.example") {
		t.Fatal("stale work disclosed a changed mapping")
	}
}

func TestEntrySharedSecretWorksAcrossNodes(t *testing.T) {
	a, redisA := testApp(t)
	b, redisB := testApp(t)
	a.EntrySecret = strings.Repeat("a", 32)
	b.EntrySecret = a.EntrySecret
	a.EntryDifficulty = 12
	b.EntryDifficulty = 12
	redisA.HSet("domain_map", "example.com", "https://a.example/")
	redisB.HSet("domain_map", "example.com", "https://a.example/")
	work := challengeFor(t, a, "")
	w := entryCall(t, b, "/_gateway/targets", map[string]any{"token": work.Token, "solution": solveWork(t, work)})
	if w.Code != 200 {
		t.Fatalf("shared secret did not work across nodes: %s", w.Body.String())
	}
}

func TestEntrySessionCookieSurvivesProxyChangesAndRejectsOtherSessions(t *testing.T) {
	app, redis := testApp(t)
	app.EntryDifficulty = 12
	redis.HSet("domain_map", "example.com", "https://a.example/")
	r := httptest.NewRequest("POST", "https://example.com/_gateway/challenge", strings.NewReader("{}"))
	r.Header.Set("Origin", "https://example.com")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	_ = (&Handler{app: app}).ServeHTTP(w, r, nil)
	cookies := w.Result().Cookies()
	if w.Code != 200 || len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].Domain != "" || cookies[0].Path != "/_gateway/" || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatal("session cookie was not securely scoped")
	}
	var work workReply
	if json.Unmarshal(w.Body.Bytes(), &work) != nil {
		t.Fatal("invalid challenge")
	}
	body, _ := json.Marshal(map[string]any{"token": work.Token, "solution": solveWork(t, work)})
	for _, valid := range []bool{false, true} {
		r := httptest.NewRequest("POST", "https://example.com/_gateway/targets", strings.NewReader(string(body)))
		r.RemoteAddr = "198.51.100.20:4567" // a different CDN/forward proxy connection
		r.Header.Set("Origin", "https://example.com")
		r.Header.Set("Content-Type", "application/json")
		if valid {
			r.AddCookie(cookies[0])
		} else {
			r.AddCookie(&http.Cookie{Name: "gateway_entry", Value: strings.Repeat("b", 32)})
		}
		w := httptest.NewRecorder()
		_ = (&Handler{app: app}).ServeHTTP(w, r, nil)
		want := 403
		if valid {
			want = 200
		}
		if w.Code != want {
			t.Fatalf("session valid=%t: got %d want %d", valid, w.Code, want)
		}
	}
}

func TestDeletedEntryDoesNotDowngradeToOfflineRecovery(t *testing.T) {
	app, redis := testApp(t)
	app.EntryDifficulty = 12
	redis.HSet("domain_map", "example.com", "https://a.example/")
	work := challengeFor(t, app, "")
	redis.HDel("domain_map", "example.com")
	w := entryCall(t, app, "/_gateway/targets", map[string]any{"token": work.Token, "solution": solveWork(t, work)})
	if w.Code != 404 {
		t.Fatal("deleted mapping must reject access instead of advertising an outage")
	}
}

func TestEntryOptionsValidationAndCaddyfile(t *testing.T) {
	parsed, err := parseApp(caddyfile.NewTestDispenser("gateway {\nentry_secret "+strings.Repeat("s", 32)+"\nentry_difficulty 14\nentry_batch_size 2\n}"), nil)
	if err != nil {
		t.Fatal(err)
	}
	var app App
	if err := json.Unmarshal(parsed.(httpcaddyfile.App).Value, &app); err != nil {
		t.Fatal(err)
	}
	if app.EntryDifficulty != 14 || app.EntryBatchSize != 2 || len(app.EntrySecret) != 32 || app.initEntry() != nil {
		t.Fatal("entry options did not round trip")
	}
	for _, a := range []*App{{EntrySecret: "short"}, {EntryDifficulty: 11}, {EntryDifficulty: 21}, {EntryBatchSize: -1}, {EntryBatchSize: 9}} {
		if a.initEntry() == nil {
			t.Fatal("invalid entry config accepted")
		}
	}
}

func TestOfflineWorkerIsScopedAndContainsNoTargets(t *testing.T) {
	app, redis := testApp(t)
	redis.HSet("domain_map", "example.com", "https://private.example/")
	w := serve(t, &Handler{app: app}, http.MethodGet, "/_gateway/sw.js", "example.com", "")
	if w.Code != 200 || w.Header().Get("Service-Worker-Allowed") != "/" || w.Header().Get("Cache-Control") != "no-cache" || strings.Contains(w.Body.String(), "private.example") || strings.Contains(w.Body.String(), "/*GATEWAY_CACHE*/") {
		t.Fatal("invalid offline worker response")
	}
	old := w.Body.String()
	app.ProbeParallelism = 2
	w = serve(t, &Handler{app: app}, http.MethodGet, "/_gateway/sw.js", "example.com", "")
	if w.Body.String() == old {
		t.Fatal("worker cache version ignored entry option changes")
	}
	if w := serve(t, &Handler{app: app}, http.MethodGet, "/_gateway/sw.js", "unknown.example", ""); w.Code != 404 {
		t.Fatal("unmapped host registered an offline worker")
	}
}
