package gateway

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
)

// Exercise the production snapshot path even when legacy support is compiled.
func TestLocalSnapshotUnderConcurrentUpdates(t *testing.T) {
	const host = "go.example.org"
	a := &App{Local: true}
	old := LocalSite{Targets: []string{"https://first.example.org", "https://second.example.org"}, FallbackURLs: []string{"https://backup.example.org"}}
	next := LocalSite{Targets: []string{"https://changed.example.org"}}
	if err := a.ReplaceLocalSites(map[string]LocalSite{host: old}, "", nil); err != nil {
		t.Fatal(err)
	}
	h := Handler{app: a}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 16 {
		wg.Go(func() {
			<-start
			for range 1000 {
				snap := a.local.Load()
				ctx := context.WithValue(context.Background(), localSnapshotKey{}, snap)
				r := httptest.NewRequestWithContext(ctx, "GET", "http://"+host+":8443/", nil)
				urls, rev, ok := h.entryMapping(httptest.NewRecorder(), r)
				if !ok || rev != snap.records[host].revision || !slices.Equal(urls, snap.records[host].targets) {
					t.Error("inconsistent targets")
					return
				}
				fb, _, e := a.fallbackTargets(ctx, r.Host)
				if e != nil || !slices.Equal(fb, snap.records[host].site.FallbackURLs) {
					t.Error("inconsistent fallback")
					return
				}
			}
		})
	}
	close(start)
	for i := range 1000 {
		v := old
		if i%2 == 0 {
			v = next
		}
		if err := a.UpdateLocalSite(host, &v); err != nil {
			t.Fatal(err)
		}
	}
	wg.Wait()
	if err := a.UpdateLocalSite(host, nil); err != nil {
		t.Fatal(err)
	}
	if ok, _ := a.allowed(context.Background(), host); ok {
		t.Fatal("removed host still authorized")
	}
}

func BenchmarkLocalRoutes(b *testing.B) {
	sites := make(map[string]LocalSite)
	for i := range 1000 {
		sites[fmt.Sprintf("host%d.example.org", i)] = LocalSite{Targets: []string{"https://one.example.org/", "https://two.example.org/", "https://three.example.org/"}}
	}
	a := &App{Local: true}
	if err := a.ReplaceLocalSites(sites, "", nil); err != nil {
		b.Fatal(err)
	}
	h := Handler{app: a}
	req := httptest.NewRequest(http.MethodGet, "http://host0.example.org/", nil)
	b.Run("mapping", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, _, ok := h.entryMapping(nil, req); !ok {
				b.Fatal("missing")
			}
		}
	})
	b.Run("edit", func(b *testing.B) {
		b.ReportAllocs()
		x, y := sites["host0.example.org"], LocalSite{Targets: []string{"https://changed.example.org/"}}
		for b.Loop() {
			if err := a.UpdateLocalSite("host0.example.org", &y); err != nil {
				b.Fatal(err)
			}
			x, y = y, x
		}
	})
}
