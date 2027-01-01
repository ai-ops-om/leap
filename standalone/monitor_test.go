package standalone

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fakeResponse(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}

func TestProbeLimitsAndExpiry(t *testing.T) {
	cfg := Settings{IPv4: "203.0.113.9"}
	p := newProbeClient(cfg)
	for _, raw := range []string{"127.0.0.1", "169.254.169.254", "10.0.0.2", "::1", "fe80::2", "::ffff:192.168.1.1", "100.64.0.1", "168.63.129.16", "64:ff9b::a00:1"} {
		ip := netip.MustParseAddr(raw)
		if routable(ip, cfg) {
			t.Fatal(raw)
		}
		p.lookup = func(context.Context, string, string) ([]netip.Addr, error) { return []netip.Addr{ip}, nil }
		if p.target(context.Background(), "https://not-public.example/") != "跳过" {
			t.Fatal("unusable address should be skipped")
		}
	}
	for _, u := range []string{"https://name:pass@example.org/", "https://example.org:8000/", "file:///tmp/invalid"} {
		if p.target(context.Background(), u) != "跳过" {
			t.Fatal("unexpected target", u)
		}
	}
	var lookups atomic.Int32
	p.http.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Host {
		case "data.iana.org":
			return fakeResponse(200, `{"services":[[["org"],["http://insecure.example/","https://registry.example/"]]]}`), nil
		case "registry.example":
			if req.URL.Path != "/domain/example.org" {
				t.Error(req.URL.Path)
			}
			lookups.Add(1)
			return fakeResponse(200, `{"ldhName":"EXAMPLE.ORG","events":[{"eventAction":"expiration","eventDate":"2028-03-01T00:00:00Z"}]}`), nil
		case "target.example":
			if req.Method != "HEAD" || req.URL.RawQuery != "" || req.Header.Get("Cookie") != "" {
				t.Error("probe sent private data")
			}
			res := fakeResponse(302, "")
			res.Header.Set("Location", "https://ignored.example/")
			return res, nil
		default:
			t.Fatal("unexpected outbound destination", req.URL.Host)
		}
		return nil, errors.New("test")
	})
	ctx := context.Background()
	if p.target(ctx, "https://target.example/go?secret=private") != "可达" {
		t.Fatal("redirect")
	}
	cache := &registryCache{}
	for _, domain := range []string{"a.example.org", "b.example.org"} {
		name, exp := cache.expiry(ctx, p, domain)
		if name != "example.org" || exp.Year() != 2028 {
			t.Fatal(name, exp)
		}
	}
	if lookups.Load() != 1 {
		t.Fatal("missing RDAP cache")
	}
	now := time.Now()
	for _, n := range []int{30, 15, 7, 3, 1} {
		if expiryStage(now, now.Add(time.Duration(n)*24*time.Hour), 1, 3, 7, 15, 30) != fmt.Sprintf("%d 天内到期", n) {
			t.Fatal(n)
		}
	}
	if expiryStage(now, time.Time{}, 1, 3, 7) != "" || expiryStage(now, now, 1) != "已到期" {
		t.Fatal("unknown vs expired")
	}
}

func waitScan(t *testing.T, s *Server) {
	t.Helper()
	end := time.Now().Add(5 * time.Second)
	for time.Now().Before(end) {
		s.mu.Lock()
		done := !s.watch.running
		s.mu.Unlock()
		if done {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("scan timed out")
}

func TestScanAndAlertLifecycle(t *testing.T) {
	s, code := newTestServer(t)
	c, csrf := setup(t, s, code)
	dnsFixture(t, s, 1)
	v := &s.store.state.Sites[0]
	v.Targets = []string{"https://down.example/hidden?key=secret"}
	v.Fallback.URLs = []string{"https://backup.example/"}
	original := configRevision(*v)
	now := time.Now()
	cfg := sampleDelivery()
	cfg.Options.Monitor = monitorOptions{DNS: true, Targets: true, Notify: true, Certificate: true, Backup: true, Update: true}
	cfg.Options.Email = false
	cfg.Options.Telegram = false
	cfg.Options.Alerts = false
	if w, _ := call(t, s, "POST", "/api/security/delivery", cfg, c, csrf); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	var sent []string
	offline := true
	s.jobs.telegram = func(_ context.Context, token, id, msg string, b []byte) error {
		if token != fakeBot || id != cfg.Options.AlertID || len(b) != 0 || strings.Contains(msg, "secret") || strings.Contains(msg, "hidden") {
			t.Error("wrong destination or unsafe body")
		}
		sent = append(sent, msg)
		if offline {
			return errDelivery
		}
		return nil
	}
	healthy := false
	p := newProbeClient(s.store.state.Settings)
	p.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		if healthy {
			return []netip.Addr{netip.MustParseAddr("203.0.113.99")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("203.0.113.88")}, nil
	}
	p.http.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if healthy && r.URL.Host == "backup.example" {
			return fakeResponse(200, ""), nil
		}
		return fakeResponse(503, ""), nil
	})
	s.watch.client = func(Settings) *probeClient { return p }
	if w, _ := call(t, s, "GET", "/api/health", nil, nil, ""); w.Code != 401 {
		t.Fatal("anonymous health")
	}
	if w, _ := call(t, s, "POST", "/api/health", nil, c, csrf); w.Code != 428 {
		t.Fatal("manual check without reauth")
	}
	if w, _ := verifiedCall(t, s, "POST", "/api/health", nil, c, csrf); w.Code != 202 {
		t.Fatal(w.Body.String())
	}
	waitScan(t, s)
	if len(s.watch.Issues) != 2 {
		t.Fatal(s.watch.Issues)
	}
	s.monitorTick(now)
	if len(sent) != 1 || !strings.Contains(sent[0], "解析异常") || !strings.Contains(sent[0], "目标异常") {
		t.Fatal(sent)
	}
	offline = false
	s.monitorTick(now.Add(time.Minute))
	if len(sent) != 1 {
		t.Fatal("retried early")
	}
	s.monitorTick(now.Add(5 * time.Minute))
	waitScan(t, s)
	s.monitorTick(now.Add(5*time.Minute + time.Second))
	if len(sent) != 2 || len(s.watch.Pending) > 0 {
		t.Fatal("duplicates", sent)
	}
	healthy = true
	s.monitorTick(now.Add(11 * time.Minute))
	waitScan(t, s)
	s.monitorTick(now.Add(11*time.Minute + time.Second))
	if len(sent) != 3 || strings.Count(sent[2], "已恢复") != 2 || len(s.watch.Issues) != 0 {
		t.Fatal(sent)
	}
	if configRevision(s.store.state.Sites[0]) != original || s.store.state.Sites[0].DNSStatus != "ready" {
		t.Fatal("monitor changed a site")
	}
	if w, _ := call(t, s, "GET", "/api/health?domain=host0.example.org", nil, c, csrf); w.Code != 200 || strings.Contains(w.Body.String(), "hidden") {
		t.Fatal("unsafe health output")
	}
}

func TestSystemEventsAndAlertSettings(t *testing.T) {
	s, code := newTestServer(t)
	setup(t, s, code)
	dnsFixture(t, s, 1)
	c := sampleDelivery()
	d, err := (deliveryConfig{}).edited(c, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	d.Pending = map[string]deliveryAttempt{"email": {Count: 3}}
	c.BotToken = ""
	c.BackupPassword = ""
	c.SMTPPassword = ""
	c.Options.Monitor = monitorOptions{Certificate: true, Backup: true, Update: true, Service: true, Daily: true}
	d, err = d.edited(c, time.Now())
	if err != nil || d.Pending["email"].Count != 3 {
		t.Fatal("monitor reset backup retries")
	}
	s.sec.Delivery = d
	s.sec.Delivery.LastDay = "9999-12-31"
	s.recordDelivery("email", "定时备份", errDelivery, true)
	if s.watch.Issues["backup/email"] != "" {
		t.Fatal("premature backup alert")
	}
	d.Pending["email"] = deliveryAttempt{Count: 4}
	s.sec.Delivery = d
	s.recordDelivery("email", "定时备份", errDelivery, true)
	if s.watch.Issues["backup/email"] == "" {
		t.Fatal("missing terminal failure")
	}
	s.recordDelivery("email", "定时备份", nil, true)
	s.checkUpdateStatus(updateInfo{Target: "v1.0.0", Phase: "rolled_back"})
	if s.watch.Issues["update/"] == "" || s.watch.Issues["backup/email"] != "" {
		t.Fatal(s.watch.Issues)
	}
	s.checkUpdateStatus(updateInfo{Target: "v1.0.0", Phase: "success"})
	s.logs.Write([]byte(`{"level":"error","logger":"tls.renew","identifier":"host0.example.org","msg":"could not get certificate from issuer"}`))
	now := time.Date(2027, 2, 1, 8, 0, 0, 0, backupZone)
	s.watch.next = now.Add(time.Hour)
	s.monitorTick(now)
	if s.watch.Issues["issuer/host0.example.org"] == "" {
		t.Fatal("missing certificate failure")
	}
	s.logs.Write([]byte(`{"level":"info","logger":"tls.renew","identifier":"host0.example.org","msg":"certificate renewed successfully"}`))
	s.watch.client = func(Settings) *probeClient { return newProbeClient(Settings{}) }
	s.monitorTick(now.Add(time.Second))
	waitScan(t, s)
	if len(s.watch.Issues) != 0 {
		t.Fatal(s.watch.Issues)
	}
	count := 0
	for _, v := range s.logs.service.recent() {
		if strings.Contains(v.Message, "访问日报") {
			count++
		}
	}
	if count != 1 {
		t.Fatal("daily report count", count)
	}
}

func TestMonitorDiskDedupeAndRecovery(t *testing.T) {
	s, code := newTestServer(t)
	setup(t, s, code)
	s.sec.Delivery.Options.Monitor = monitorOptions{Disk: true, Notify: true}
	s.checkDisk(&diskUsage{Total: 100, Available: 9})
	s.checkDisk(&diskUsage{Total: 100, Available: 6})
	if len(s.watch.Pending) != 1 || len(s.logs.service.recent()) != 1 {
		t.Fatal("disk alerts not merged")
	}
	clear(s.watch.Pending)
	s.checkDisk(nil)
	if len(s.watch.Issues) != 1 {
		t.Fatal("unknown disk state cleared alarm")
	}
	s.checkDisk(&diskUsage{Total: 100, Available: 11})
	if !strings.Contains(s.watch.Pending["disk/"], "已恢复") {
		t.Fatal("missing recovery")
	}
}

func TestMonitorOnlyTelegram(t *testing.T) {
	d := sampleDelivery()
	d.Options = deliveryOptions{Monitor: monitorOptions{DNS: true, Notify: true}}
	d.BackupPassword = ""
	d.SMTPPassword = ""
	if _, e := (deliveryConfig{}).edited(d, time.Now()); e == nil {
		t.Fatal("no recipient")
	}
	d.Options.AlertID = "12345678"
	cfg, e := (deliveryConfig{}).edited(d, time.Now())
	if e != nil || cfg.BotToken == "" || cfg.enabled() {
		t.Fatal("monitor required backup", e)
	}
	d.Options.Monitor = monitorOptions{}
	cfg, e = cfg.edited(d, time.Now())
	if e != nil || cfg.BotToken != "" {
		t.Fatal("unused credential retained")
	}
}
