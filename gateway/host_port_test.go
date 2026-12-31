package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestListenerPortUsesHostnameMappingWithExactOverride(t *testing.T) {
	for _, cached := range []bool{false, true} {
		a, redis := testApp(t)
		if cached {
			a.cache = newMappingCache(100, time.Minute, time.Second)
		}
		redis.HSet("domain_map", "example.com", "https://target.example/")
		redis.HSet("domain_map", "example.com:9443", "")
		redis.HSet("domain_map_fallbacks", "example.com", `{"urls":["https://backup.example/"]}`)
		before := redis.Dump()
		for _, tc := range []struct {
			host, site, raw string
			ok              bool
		}{
			{"example.com:8443", "example.com", "https://target.example/", true},
			{"example.com:9443", "example.com:9443", "", true},
			{"example.com:0", "", "", false},
			{"example.com:65536", "", "", false},
			{"EXAMPLE.COM:8443", "", "", false},
			{"example.com.:8443", "", "", false},
		} {
			site, raw, err := a.mappingForHost(context.Background(), tc.host)
			if (err == nil) != tc.ok || tc.ok && (site != tc.site || raw != tc.raw) {
				t.Fatalf("host %s: %q %q %v", tc.host, site, raw, err)
			}
			allowed, err := a.allowed(context.Background(), tc.host)
			if err != nil || allowed != tc.ok {
				t.Fatalf("permission %s: %v %v", tc.host, allowed, err)
			}
		}
		fallback, _, err := a.fallbackTargets(context.Background(), "example.com:8443")
		if err != nil || len(fallback) != 1 || fallback[0] != "https://backup.example/" {
			t.Fatalf("fallback: %v %v", fallback, err)
		}
		fallback, _, err = a.fallbackTargets(context.Background(), "example.com:9443")
		if err != nil || len(fallback) != 0 {
			t.Fatal("explicit port inherited another site's fallbacks")
		}
		if w := serve(t, &Handler{app: a}, "GET", "/", "example.com:8443", ""); w.Code != 200 || w.Header().Get("X-Gateway-Entry") != "1" {
			t.Fatalf("entry: %d", w.Code)
		}
		if redis.Dump() != before {
			t.Fatal("port routing changed Redis data")
		}
	}
}

func TestPortEntryProofRetainsOriginalOrigin(t *testing.T) {
	a, redis := testApp(t)
	a.EntryDifficulty = 12
	redis.HSet("domain_map", "example.com", "https://target.example/")
	call := func(host, origin, path string, body any) *httptest.ResponseRecorder {
		encoded, _ := json.Marshal(body)
		r := httptest.NewRequest("POST", path, strings.NewReader(string(encoded)))
		r.Host = host
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.AddCookie(&http.Cookie{Name: "gateway_entry", Value: strings.Repeat("a", 32)})
		w := httptest.NewRecorder()
		if err := (&Handler{app: a}).ServeHTTP(w, r, nil); err != nil {
			t.Fatal(err)
		}
		return w
	}
	w := call("example.com:8443", "https://example.com:8443", "/_gateway/challenge", map[string]string{"cursor": ""})
	var work workReply
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &work) != nil {
		t.Fatalf("challenge %d: %s", w.Code, w.Body.String())
	}
	body := map[string]any{"token": work.Token, "solution": solveWork(t, work)}
	if w := call("example.com:8443", "https://example.com", "/_gateway/targets", body); w.Code != 403 {
		t.Fatalf("wrong Origin allowed: %d", w.Code)
	}
	if w := call("example.com:9443", "https://example.com:9443", "/_gateway/targets", body); w.Code != 403 {
		t.Fatalf("cross-port proof allowed: %d", w.Code)
	}
	w = call("example.com:8443", "https://example.com:8443", "/_gateway/targets", body)
	var batch batchReply
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &batch) != nil || len(batch.URLs) != 1 || batch.URLs[0] != "https://target.example/" {
		t.Fatalf("batch %d: %s", w.Code, w.Body.String())
	}
}
