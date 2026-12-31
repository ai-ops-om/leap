package gateway

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/ai-ops-om/leap/gateway/internal/redisstore"
)

type countingHook struct {
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (h *countingHook) DialHook(next redis.DialHook) redis.DialHook {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		return next(ctx, network, address)
	}
}

func (h *countingHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func (h *countingHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		err := next(ctx, cmd)
		if cmd.Name() == "hget" {
			h.calls.Add(1)
			if h.started != nil {
				h.once.Do(func() { close(h.started); <-h.release })
			}
		}
		return err
	}
}

func TestMappingCacheCoalescesAndInvalidates(t *testing.T) {
	a, server := testApp(t)
	a.cache = newMappingCache(100, 3*time.Second, time.Second)
	server.HSet("domain_map", "example.com", "https://old.example/")
	hook := &countingHook{started: make(chan struct{}), release: make(chan struct{})}
	a.client.(redisstore.Client).AddHook(hook)
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Go(func() {
			value, err := a.rawMapping(context.Background(), "example.com")
			if err != nil || value != "https://old.example/" {
				t.Errorf("lookup: %s %v", value, err)
			}
		})
	}
	<-hook.started
	close(hook.release)
	wg.Wait()
	if hook.calls.Load() != 1 {
		t.Fatalf("50 concurrent lookups made %d HGET calls", hook.calls.Load())
	}
	server.HSet("domain_map", "example.com", "https://new.example/")
	if value, _ := a.rawMapping(context.Background(), "example.com"); value != "https://old.example/" {
		t.Fatal("cache did not serve within its TTL")
	}
	a.cache.clear()
	if value, _ := a.rawMapping(context.Background(), "example.com"); value != "https://new.example/" {
		t.Fatal("explicit invalidation did not expose new data")
	}
	if _, err := a.rawMapping(context.Background(), "missing.example"); !errors.Is(err, errMissing) {
		t.Fatal(err)
	}
	server.HSet("domain_map", "missing.example", "")
	if ok, _ := a.allowed(context.Background(), "missing.example"); ok {
		t.Fatal("negative entry was not cached")
	}
	a.cache.clear()
	if ok, err := a.allowed(context.Background(), "missing.example"); !ok || err != nil {
		t.Fatalf("empty mapped domain must remain authorized: %v %v", ok, err)
	}
}

func TestInvalidationDoesNotCacheInflightOldResult(t *testing.T) {
	a, server := testApp(t)
	a.cache = newMappingCache(10, time.Minute, time.Second)
	server.HSet("domain_map", "example.com", "https://old.example/")
	hook := &countingHook{started: make(chan struct{}), release: make(chan struct{})}
	a.client.(redisstore.Client).AddHook(hook)
	done := make(chan struct{})
	go func() { _, _ = a.rawMapping(context.Background(), "example.com"); close(done) }()
	<-hook.started
	a.cache.clear()
	server.HSet("domain_map", "example.com", "https://new.example/")
	close(hook.release)
	<-done
	if value, err := a.rawMapping(context.Background(), "example.com"); err != nil || value != "https://new.example/" {
		t.Fatalf("stale inflight data was cached: %s %v", value, err)
	}
}

func TestExpiredCacheFailsClosedAndLivenessDoesNotNeedRedis(t *testing.T) {
	a, server := testApp(t)
	a.cache = newMappingCache(2, 20*time.Millisecond, 5*time.Millisecond)
	server.HSet("domain_map", "example.com", "https://target.example/")
	_, _ = a.rawMapping(context.Background(), "example.com")
	server.SetError("ERR unavailable")
	if _, err := a.rawMapping(context.Background(), "example.com"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(25 * time.Millisecond)
	if _, err := a.rawMapping(context.Background(), "example.com"); err == nil {
		t.Fatal("expired data was served after Redis failed")
	}
	h := &Handler{app: a}
	if w := serve(t, h, http.MethodGet, "/livez", "localhost", ""); w.Code != 200 {
		t.Fatal("liveness depends on Redis")
	}
	if w := serve(t, h, http.MethodGet, "/readyz", "localhost", ""); w.Code != 503 {
		t.Fatal("readiness hid Redis failure")
	}
}

func TestTargetCleaningAndReportValidation(t *testing.T) {
	urls, ignored, err := parseTargets(`[" https://a.example/ ","javascript:alert(1)","https://a.example/","https://b.example/"]`)
	if err != nil || ignored != 2 || len(urls) != 2 || urls[0] != "https://a.example/" || urls[1] != "https://b.example/" {
		t.Fatalf("cleaning did not retain priority: %v %d %v", urls, ignored, err)
	}
	a, server := testApp(t)
	server.HSet("domain_map", "example.com", `["https://a.example/","https://b.example/"]`)
	h := &Handler{app: a}
	for _, body := range []string{`{"domain":"other.example","failed_urls":["https://a.example/"]}`, `{"domain":"example.com","failed_urls":["https://unrelated.example/"]}`, `{"domain":"example.com","failed_urls":[]}`} {
		if w := serve(t, h, "POST", "/log_fail", "example.com", body); w.Code != 400 {
			t.Fatalf("unverified report accepted: %s", body)
		}
	}
	for i := 0; i < 2; i++ {
		w := serve(t, h, "POST", "/log_fail", "example.com", `{"domain":"example.com","failed_urls":["https://a.example/"]}`)
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
	}
	if a.reportsDeduped.Load() != 1 {
		t.Fatal("duplicate failure report was not aggregated")
	}
}
