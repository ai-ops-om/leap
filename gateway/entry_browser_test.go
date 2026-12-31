package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
)

// Optional real-browser coverage; all traffic and Redis data remain local.
func TestEntryBrowserFlow(t *testing.T) {
	if os.Getenv("GATEWAY_BROWSER_CHECK") != "1" {
		t.Skip("set GATEWAY_BROWSER_CHECK=1 to run Chrome integration")
	}
	app, redis := testApp(t)
	app.ProbeMode = "http"
	app.ProbeParallelism = 2
	app.EntryDifficulty = 16
	var mu sync.Mutex
	state := struct {
		EntryDown   bool     `json:"entryDown"`
		AllFail     bool     `json:"allFail"`
		PrimaryFail bool     `json:"primaryFail"`
		Probes      []string `json:"probes"`
		Verified    int      `json:"verified"`
	}{Probes: []string{}}
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		mu.Lock()
		if r.Method == "HEAD" {
			state.Probes = append(state.Probes, "/fallback")
		}
		failed := state.AllFail
		mu.Unlock()
		if failed {
			w.WriteHeader(503)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<!doctype html><title>兜底页</title>"))
	}))
	defer fallback.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_test/state" {
			mu.Lock()
			defer mu.Unlock()
			if r.Method == "POST" {
				var change struct {
					EntryDown      bool `json:"entryDown"`
					AllFail        bool `json:"allFail"`
					PrimaryFail    bool `json:"primaryFail"`
					EnableFallback bool `json:"enableFallback"`
				}
				if json.NewDecoder(r.Body).Decode(&change) != nil {
					w.WriteHeader(400)
					return
				}
				state.EntryDown = change.EntryDown
				state.AllFail = change.AllFail
				state.PrimaryFail = change.PrimaryFail
				if change.EnableFallback {
					raw, _ := json.Marshal(fallbackConfig{URLs: []string{fallback.URL + "/fallback"}})
					redis.HSet("domain_map_fallbacks", r.Host, string(raw))
					app.cache.clear()
				}
			}
			_ = json.NewEncoder(w).Encode(state)
			return
		}
		mu.Lock()
		if strings.HasPrefix(r.URL.Path, "/candidate/") {
			if r.Method == "HEAD" {
				state.Probes = append(state.Probes, r.URL.Path)
			}
			fail := state.AllFail || state.PrimaryFail || r.URL.Path != "/candidate/d"
			mu.Unlock()
			if fail {
				w.WriteHeader(503)
			} else {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write([]byte("<!doctype html><title>目标页</title><p>目标页</p>"))
			}
			return
		}
		if state.EntryDown && (r.URL.Path == "/" || r.URL.Path == "/entry" || r.URL.Path == "/_gateway/challenge" || r.URL.Path == "/_gateway/targets") {
			mu.Unlock()
			w.WriteHeader(503)
			return
		}
		mu.Unlock()
		response := httptest.NewRecorder()
		_ = (&Handler{app: app}).ServeHTTP(response, r, nil)
		if r.URL.Path == "/_gateway/targets" && response.Code == 200 {
			mu.Lock()
			state.Verified++
			mu.Unlock()
		}
		for key, values := range response.Header() {
			for _, value := range values {
				w.Header().Add(key, value)
			}
		}
		w.WriteHeader(response.Code)
		_, _ = w.Write(response.Body.Bytes())
	}))
	defer server.Close()
	targets := []string{}
	for _, name := range []string{"a", "b", "c", "d"} {
		targets = append(targets, server.URL+"/candidate/"+name)
	}
	encoded, _ := json.Marshal(targets)
	redis.HSet("domain_map", strings.TrimPrefix(server.URL, "http://"), string(encoded))
	command := exec.Command("node", "../scripts/test-entry-browser.mjs", server.URL, fallback.URL+"/fallback")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("browser integration: %v\n%s", err, output)
	} else {
		t.Log(string(output))
	}
}
