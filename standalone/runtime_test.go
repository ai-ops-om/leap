package standalone

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ai-ops-om/leap/gateway"
	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddypki"
	_ "github.com/caddyserver/caddy/v2/modules/standard"
)

// Exercise actual Caddy listeners and config replacement without contacting DNS or ACME.
func TestLocalGatewayRoutesAfterSyncAndRemovesDisabledHost(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	s, code := newTestServer(t)
	s.options.HTTPPort = port
	s.apply = s.applyGateway
	if err = s.StartGateway(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := caddy.Stop(); err != nil {
			t.Error(err)
		}
	})
	cookie, csrf := setup(t, s, code)
	driver := &fakeDNS{zones: []Zone{{ID: "zone", Name: "example.com"}}}
	s.factory = func(a Account) DNS { return driver }
	w, account := verifiedCall(t, s, "POST", "/api/accounts", map[string]string{"name": "Test", "provider": "cloudflare", "token": "test-only"}, cookie, csrf)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	w, _ = verifiedCall(t, s, "PUT", "/api/settings", Settings{IPv4: "203.0.113.10"}, cookie, csrf)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	client := http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	const target = "https://target.example.org/start?from=web"
	check := func(host string, expected int) {
		t.Helper()
		req, _ := http.NewRequestWithContext(context.Background(), "GET", "http://127.0.0.1:"+strconv.Itoa(port)+"/?private=redacted-query", nil)
		req.Header.Set("X-Test", "redacted-header")
		req.Host = host
		resp, e := client.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer resp.Body.Close()
		page, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != expected || expected == 200 && (resp.Header.Get("Location") != "" || resp.Header.Get("X-Gateway-Entry") != "1" || !strings.Contains(string(page), "点击进入") || strings.Contains(string(page), target)) {
			t.Fatalf("host %s: status %d location %s", host, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	check("go.example.com", 404)
	body := map[string]any{"domain": "go.example.com", "target": target, "account_id": account["account"].(map[string]any)["id"], "zone": Zone{ID: "zone", Name: "example.com"}, "enabled": true, "code": 302}
	w, site := verifiedCall(t, s, "POST", "/api/sites", body, cookie, csrf)
	if w.Code != 200 || site["dns_status"] != "ready" {
		t.Fatal(w.Body.String())
	}
	check("go.example.com", 200)
	check("unknown.example.com", 404)
	if len(s.logs.service.recent()) == 0 {
		t.Fatal("no Caddy service logs")
	}
	w, _ = call(t, s, "GET", "/api/logs?kind=requests", nil, nil, "")
	if w.Code != 401 {
		t.Fatal("anonymous log access")
	}
	w, _ = call(t, s, "GET", "/api/logs?kind=requests", nil, cookie, csrf)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "go.example.com") || strings.Contains(w.Body.String(), "redacted-") {
		t.Fatal("invalid access log or sensitive data")
	}

	// The access writer receives completed requests for both known and unknown hosts.
	s.logs.monitor.sample()
	if n := s.logs.monitor.snapshot().Requests; n != 3 {
		t.Fatalf("gateway request count: %d", n)
	}
	body["enabled"] = false
	w, _ = verifiedCall(t, s, "PUT", "/api/sites/"+site["id"].(string), body, cookie, csrf)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	check("go.example.com", 404)
}

func TestOnDemandTLSFirstVisit(t *testing.T) {
	port := func() int {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		return l.Addr().(*net.TCPAddr).Port
	}
	o := Options{DataDir: t.TempDir(), AdminListen: "127.0.0.1:18080", HTTPPort: port(), HTTPSPort: port()}
	const host = "first-visit.example.com"
	state := state{Password: "test", Sites: []Site{{Enabled: true, DNSStatus: "ready", Domain: host, Target: "https://example.org"}}}
	raw, err := runtimeConfig(o, state)
	if err != nil {
		t.Fatal(err)
	}
	// Keep the real on-demand policy and gateway permission, using a temporary
	// Caddy CA for this test only. Never install a CA or contact a public issuer.
	var cfg map[string]any
	if err = json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	apps := cfg["apps"].(map[string]any)
	apps["pki"] = map[string]any{"certificate_authorities": map[string]any{"local": map[string]any{"install_trust": false}}}
	auto := apps["tls"].(map[string]any)["automation"].(map[string]any)
	policies := auto["policies"].([]any)
	if len(policies) != 1 || policies[0].(map[string]any)["on_demand"] != true {
		t.Fatal("expected on-demand policy")
	}
	policies[0].(map[string]any)["issuers"] = []any{map[string]string{"module": "internal"}}
	raw, err = json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = caddy.Load(raw, false); err != nil {
		t.Fatal(err)
	}
	defer caddy.Stop()
	ctx := caddy.ActiveContext()
	g, err := ctx.App("gateway")
	if err != nil {
		t.Fatal(err)
	}
	if err = g.(*gateway.App).ReplaceLocalSites(localSites(state), "", nil); err != nil {
		t.Fatal(err)
	}
	pki, err := ctx.App("pki")
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(pki.(*caddypki.PKI).CAs["local"].RootCertificate())
	connect := func(name string) (*tls.Conn, error) {
		return tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", "127.0.0.1:"+strconv.Itoa(o.HTTPSPort), &tls.Config{RootCAs: roots, ServerName: name})
	}
	if conn, e := connect("unknown.example.com"); e == nil {
		conn.Close()
		t.Fatal("issued for unknown SNI")
	}
	if len(certificates(filepath.Join(o.DataDir, state.certificateDir()))) != 0 {
		t.Fatal("issued before first visit")
	}
	var first *x509.Certificate
	for i := 0; i < 2; i++ {
		conn, err := connect(host)
		if err != nil {
			t.Fatal(err)
		}
		cert := conn.ConnectionState().PeerCertificates[0]
		conn.Close()
		if _, ok := certificates(filepath.Join(o.DataDir, state.certificateDir()))[host]; !ok {
			t.Fatal("missing stored certificate")
		}
		if first != nil && !cert.Equal(first) {
			t.Fatal("certificate was not reused")
		}
		first = cert
	}
}
func TestLogLimit(t *testing.T) {
	var r logRing
	for i := 0; i < logCapacity+12; i++ {
		r.add(logEntry{})
	}
	rows := r.recent()
	if len(rows) != logCapacity || rows[0].ID != logCapacity+12 || rows[logCapacity-1].ID != 13 {
		t.Fatal("ring ordering or size")
	}
}
