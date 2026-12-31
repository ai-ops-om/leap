package standalone

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
	"golang.org/x/crypto/bcrypt"
)

func exampleState(n int) state {
	v := state{Version: 1, Settings: Settings{IPv4: "203.0.113.99"}}
	for i := range n {
		v.Sites = append(v.Sites, Site{ID: fmt.Sprint(i), Domain: fmt.Sprintf("host%d.example.org", i), Enabled: true, DNSStatus: "ready", AccountID: "a", Zone: Zone{"zone", "example.org"}, Targets: []string{"https://one.example.org/", "https://two.example.org/", "https://three.example.org/"}, CreatedAt: "2026-12-31T00:00:00Z"})
	}
	return v
}

func BenchmarkCopyState(b *testing.B) {
	for _, n := range []int{10, 1000} {
		v := exampleState(n)
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = copyState(v)
			}
		})
	}
}

type heldProvider struct {
	fakeDNS
	active, peak     atomic.Int32
	reached, release chan struct{}
}

func (d *heldProvider) Records(ctx context.Context, z Zone) ([]record, error) {
	n := d.active.Add(1)
	defer d.active.Add(-1)
	for old := d.peak.Load(); old < n; old = d.peak.Load() {
		if d.peak.CompareAndSwap(old, n) {
			break
		}
	}
	select {
	case d.reached <- struct{}{}:
	default:
	}
	select {
	case <-d.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return d.records, nil
}

func dnsFixture(t *testing.T, s *Server, count int) {
	v := exampleState(count)
	v.Password = s.store.state.Password
	v.Accounts = []Account{{ID: "a", Name: "account", Provider: "cloudflare", Sealed: s.store.seal("a", "test")}}
	if err := s.store.save(v); err != nil {
		t.Fatal(err)
	}
}

func TestBoundedConcurrentDNS(t *testing.T) {
	s, code := newTestServer(t)
	cookie, csrf := setup(t, s, code)
	const count = 12
	dnsFixture(t, s, count)
	// Measure provider contention independently of twelve password hashes
	// under the race detector. The request still passes normal authentication.
	hash, err := bcrypt.GenerateFromPassword([]byte(ownerPass), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	s.store.state.Password = string(hash)
	d := &heldProvider{reached: make(chan struct{}, count), release: make(chan struct{})}
	d.zones = []Zone{{"zone", "example.org"}}
	for _, site := range s.store.state.Sites {
		d.records = append(d.records, record{ID: site.ID, Type: "A", Name: site.Domain, Value: "203.0.113.99"})
	}
	s.factory = func(Account) DNS { return d }
	var once sync.Once
	release := func() { once.Do(func() { close(d.release) }) }
	defer release()
	finished := make(chan bool, count)
	for i := range count {
		go func() {
			w, res := verifiedCall(t, s, "POST", fmt.Sprintf("/api/sites/%d/sync", i), nil, cookie, csrf)
			finished <- w.Code == 200 && res["dns_status"] == "ready"
		}()
	}
	for range 4 {
		select {
		case <-d.reached:
		case <-time.After(5 * time.Second):
			t.Fatal("DNS did not run concurrently")
		}
	}
	available := make(chan bool, 1)
	go func() {
		w, _ := call(t, s, "GET", "/api/security/heartbeat", nil, cookie, "")
		available <- w.Code == 200
	}()
	select {
	case ok := <-available:
		if !ok {
			t.Fatal("heartbeat failed")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("heartbeat blocked behind DNS")
	}
	release()
	for range count {
		if !<-finished {
			t.Fatal("sync failed")
		}
	}
	if n := d.peak.Load(); n != 4 {
		t.Fatalf("peak %d", n)
	}
	for _, site := range s.store.state.Sites {
		if len(site.Managed) != 1 || site.Managed[0].ID != site.ID || site.SyncedAt == "" {
			t.Fatal("lost merge", site.ID)
		}
	}
}

type flakyProvider struct {
	fakeDNS
	offline bool
}

func (p *flakyProvider) Records(ctx context.Context, z Zone) ([]record, error) {
	if p.offline {
		return nil, errors.New("unavailable")
	}
	return p.fakeDNS.Records(ctx, z)
}

func TestDNSRetryRevalidates(t *testing.T) {
	for _, conflict := range []bool{true, false} {
		s, code := newTestServer(t)
		cookie, csrf := setup(t, s, code)
		dnsFixture(t, s, 1)
		d := &flakyProvider{offline: true}
		d.zones = []Zone{{"zone", "example.org"}}
		s.factory = func(Account) DNS { return d }
		w, _ := verifiedCall(t, s, "POST", "/api/sites/0/sync", nil, cookie, csrf)
		site := s.store.state.Sites[0]
		if w.Code != 200 || site.RetryAt <= time.Now().Unix() {
			t.Fatal("failed to schedule retry")
		}
		d.offline = false
		if conflict {
			d.records = []record{{ID: "other", Type: "A", Name: site.Domain, Value: "203.0.113.77"}}
		}
		s.retryDue(time.Unix(site.RetryAt, 0))
		deadline := time.Now().Add(3 * time.Second)
		for {
			s.mu.Lock()
			done := len(s.dnsJobs.busy) == 0
			site = s.store.state.Sites[0]
			s.mu.Unlock()
			if done {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("worker pending")
			}
			time.Sleep(time.Millisecond)
		}
		if site.RetryAt != 0 || conflict && (len(d.writes) != 0 || site.DNSStatus != "error") || !conflict && (len(d.writes) != 1 || site.DNSStatus != "ready") {
			t.Fatal(site)
		}
	}
}

func TestIncrementalHistoryAndState(t *testing.T) {
	s, code := newTestServer(t)
	c, csrf := setup(t, s, code)
	get := func(path string) map[string]any {
		w, v := call(t, s, "GET", "/api/"+path, nil, c, "")
		if w.Code != 200 {
			t.Fatal(w.Code)
		}
		return v
	}
	state := get("state")
	q := "state?revision=" + state["revision"].(string)
	if get(q)["unchanged"] != true {
		t.Fatal("unchanged response")
	}
	if w, _ := call(t, s, "POST", "/api/groups", map[string]string{"action": "save", "name": "test"}, c, csrf); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if get(q)["unchanged"] == true {
		t.Fatal("mutation ignored")
	}
	s.logs.requests.add(logEntry{Path: "/first"})
	stream := get("logs?kind=requests")["stream"].(string)
	for i := range 3 {
		s.logs.requests.add(logEntry{Path: fmt.Sprint(i)})
	}
	for suffix, want := range map[string]int{"&after=1&stream=" + stream: 3, "&after=4&stream=" + stream: 0, "&after=4&stream=old": 4} {
		if rows := get("logs?kind=requests" + suffix)["entries"].([]any); len(rows) != want {
			t.Fatal(suffix)
		}
	}
	events := get("security/audit")["events"].([]any)
	id := events[0].(map[string]any)["id"]
	if rows := get(fmt.Sprintf("security/audit?stream=%s&after=%.0f", stream, id))["events"].([]any); len(rows) != 0 {
		t.Fatal("audit duplicated")
	}
}

func TestCrashReplaySnapshotCompactAndRollback(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	base := exampleState(1)
	base.Password = "initialized"
	base.Sites[0].Targets = nil
	base.Sites[0].Target = "https://legacy.example.org/"
	if err = st.save(base); err != nil {
		t.Fatal(err)
	}
	if err = st.db.Close(); err != nil {
		t.Fatal(err)
	}
	opts := Options{DataDir: dir, AdminListen: ":8080", HTTPPort: 80, HTTPSPort: 443, Version: "v0.3.0"}
	s, _, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	s.apply = func(state) error { return nil }
	if s.store.state.Sites[0].Targets[0] != base.Sites[0].Target {
		t.Fatal("lost legacy URL")
	}
	snap := filepath.Join(dir, "gateway.pre-upgrade.db")
	if info, e := os.Stat(snap); e != nil || info.Mode().Perm() != 0600 {
		t.Fatal("snapshot missing or unsafe")
	}
	v := exampleState(2)
	v.Password = base.Password
	if err = s.commitSite(v, 1); err != nil {
		t.Fatal(err)
	}
	if err = s.commitSite(v, 0); err != nil {
		t.Fatal(err)
	}
	crashDir := t.TempDir()
	if err = s.store.db.View(func(tx *bolt.Tx) error { return tx.CopyFile(filepath.Join(crashDir, "gateway.db"), 0600) }); err != nil {
		t.Fatal(err)
	}
	key, err := os.ReadFile(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(crashDir, "master.key"), key, 0600); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir, crashDir} {
		if err = CompactDatabase(path); err != nil {
			t.Fatal(err)
		}
		reopened, e := openStore(path)
		if e != nil {
			t.Fatal(e)
		}
		if len(reopened.state.Sites) != 2 || !slices.Equal(reopened.state.Sites[0].Targets, v.Sites[0].Targets) || reopened.patched != (path == crashDir) {
			t.Fatal("site lost after restart")
		}
		reopened.db.Close()
	}
}

func TestExpiredUsageRemoved(t *testing.T) {
	s, _ := newTestServer(t)
	s.observe("keep", "", nil)
	s.observe("old", "", nil)
	s.observe("removed", "", nil)
	s.stats.flush()
	s.stats.mu.Lock()
	s.stats.swept = 0
	s.stats.entries["old"].Hours = [24]hour{}
	s.stats.mu.Unlock()
	s.stats.retain([]Site{{Domain: "keep"}, {Domain: "old"}})
	s.stats.flush()
	if err := s.store.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte("usage"))
		if b == nil || b.Get([]byte("keep")) == nil || b.Stats().KeyN != 1 {
			return errors.New("retention failed")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestBackupRetriesOnlyFailedChannel(t *testing.T) {
	s, code := newTestServer(t)
	cookie, csrf := setup(t, s, code)
	var sent, mailed atomic.Int32
	s.jobs.telegram = func(context.Context, string, string, string, []byte) error {
		if sent.Add(1) == 1 {
			return errDelivery
		}
		return nil
	}
	s.jobs.email = func(context.Context, deliveryConfig, string, []byte) error { mailed.Add(1); return nil }
	w, _ := call(t, s, "POST", "/api/security/delivery", sampleDelivery(), cookie, csrf)
	if w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	due := time.Now().In(backupZone).AddDate(0, 0, 1)
	due = time.Date(due.Year(), due.Month(), due.Day(), 3, 0, 0, 0, backupZone)
	for _, m := range []int{0, 4, 5, 60} {
		s.schedule(due.Add(time.Duration(m) * time.Minute))
		deadline := time.Now().Add(5 * time.Second)
		for {
			s.mu.Lock()
			done := !s.jobs.running
			s.mu.Unlock()
			if done {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("timeout")
			}
			time.Sleep(time.Millisecond)
		}
		if m == 4 && sent.Load() != 1 {
			t.Fatal("retried early")
		}
	}
	if sent.Load() != 2 || mailed.Load() != 1 || len(s.sec.Delivery.Pending) != 0 || !strings.Contains(s.sec.Delivery.Results["telegram"].Message, "成功") {
		t.Fatal("retry count or status")
	}
}

func TestBatchSyncOutlivesSubmission(t *testing.T) {
	s, code := newTestServer(t)
	c, csrf := setup(t, s, code)
	const count = 8
	dnsFixture(t, s, count)
	d := &heldProvider{reached: make(chan struct{}, count), release: make(chan struct{})}
	d.zones = []Zone{{"zone", "example.org"}}
	ids := []string{}
	for _, v := range s.store.state.Sites {
		ids = append(ids, v.ID)
		d.records = append(d.records, record{ID: v.ID, Name: v.Domain, Value: "203.0.113.99", Type: "A"})
	}
	s.factory = func(Account) DNS { return d }
	var once sync.Once
	release := func() { once.Do(func() { close(d.release) }) }
	defer release()
	body := map[string]any{"action": "sync", "ids": ids}
	w, progress := verifiedCall(t, s, "POST", "/api/batch", body, c, csrf)
	if w.Code != 202 || progress["done"] != float64(0) {
		t.Fatal(w.Body.String())
	}
	path := "/api/batch/sync?id=" + progress["id"].(string)
	for range 4 {
		select {
		case <-d.reached:
		case <-time.After(3 * time.Second):
			t.Fatal("no concurrent work")
		}
	}
	if w, _ := call(t, s, "GET", path, nil, nil, ""); w.Code != 401 {
		t.Fatal("anonymous status")
	}
	release()
	deadline := time.Now().Add(5 * time.Second)
	for {
		w, status := call(t, s, "GET", path, nil, c, csrf)
		if w.Code != 200 || status["failures"] != nil {
			t.Fatal(w.Body.String())
		}
		if status["done"] == float64(count) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("stuck batch")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if d.peak.Load() != 4 {
		t.Fatal("incorrect limit")
	}
}

func TestCertificateCacheInvalidation(t *testing.T) {
	s, _ := newTestServer(t)
	dir := t.TempDir()
	first := s.certs.get(dir)
	first["probe"] = certificate{}
	if _, ok := s.certs.get(dir)["probe"]; !ok {
		t.Fatal("missing cache hit")
	}
	s.logs.Write([]byte(`{"logger":"tls.renew","msg":"certificate renewed"}`))
	if _, ok := s.certs.get(dir)["probe"]; ok {
		t.Fatal("stale data after renewal")
	}
}
