package standalone

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddypki"
)

func TestMutationsRequireFreshIdentity(t *testing.T) {
	s, code := newTestServer(t)
	c, csrf := setup(t, s, code)
	dnsFixture(t, s, 1)
	s.factory = func(Account) DNS { t.Fatal("provider called before reauthentication"); return nil }
	before := s.store.revision
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{"POST", "sites", map[string]any{"domain": "host0.example.org"}},
		{"PUT", "sites/0", map[string]any{"domain": "host0.example.org", "targets": []string{"https://other.example.org"}}},
		{"DELETE", "sites/0", nil},
		{"POST", "sites/0/sync", nil},
		{"POST", "batch", map[string]any{"ids": []string{"0"}, "action": "sync"}},
		{"POST", "batch", map[string]any{"ids": []string{"0"}, "action": "delete"}},
		{"POST", "accounts", map[string]string{"provider": "cloudflare", "name": "new"}},
		{"PUT", "accounts/a", map[string]string{"provider": "cloudflare", "name": "changed"}},
		{"DELETE", "accounts/a", nil},
		{"POST", "accounts/a/cleanup", map[string]any{"domain": "old.example.org", "records": []any{map[string]string{"id": "r"}}}},
		{"PUT", "settings", Settings{IPv4: "203.0.113.8"}},
		{"POST", "update", map[string]string{"version": "v1.0.0"}},
	} {
		w, out := call(t, s, tc.method, "/api/"+tc.path, tc.body, c, csrf)
		if w.Code != 428 || out["action"] == nil || out["mfa"] != false {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
	if s.store.revision != before {
		t.Fatal("unverified change")
	}
	next := s.sec
	next.Secret = "JBSWY3DPEHPK3PXP"
	recovery := recoveryCodes(&next)
	if err := s.saveSecurity(next); err != nil {
		t.Fatal(err)
	}
	in := map[string]string{"ipv4": "203.0.113.67", "current_password": ownerPass}
	if w, _ := call(t, s, "PUT", "/api/settings", in, c, csrf); w.Code != 403 {
		t.Fatal("accepted password only with MFA")
	}
	in["otp"] = recovery[0]
	if w, _ := call(t, s, "PUT", "/api/settings", in, c, csrf); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	in["ipv4"] = "203.0.113.66"
	if w, _ := call(t, s, "PUT", "/api/settings", in, c, csrf); w.Code != 403 || s.store.state.Settings.IPv4 != "203.0.113.67" {
		t.Fatal("replayed recovery")
	}
	for _, e := range s.readAudit(auditLimit) {
		data, _ := json.Marshal(e)
		if strings.Contains(string(data), ownerPass) || strings.Contains(string(data), recovery[0]) {
			t.Fatal("audit leaked credentials")
		}
	}
}

func TestProtectionGuards(t *testing.T) {
	s, code := newTestServer(t)
	c, csrf := setup(t, s, code)
	s.options.HTTPOnly = false
	s.store.state.AdminHTTPS = adminHTTPS{Domain: "panel.example.org"}
	input := map[string]any{"domain": "panel.example.org", "stealth": true, "current_password": ownerPass}
	save := func(status int) {
		t.Helper()
		w, _ := call(t, s, "PUT", "/api/admin-access", input, c, csrf)
		if w.Code != status {
			t.Fatalf("want %d got %d: %s", status, w.Code, w.Body.String())
		}
	}
	save(409)
	s.store.state.AdminHTTPS.AllowedIPs = "192.0.2.2"
	save(409)
	s.store.state.AdminHTTPS.AllowedIPs = "192.0.2.1"
	input["local_only"] = true
	save(403)
	req := httptest.NewRequest("PUT", "http://panel.example.org/api/admin-access", nil)
	req.RemoteAddr = "192.0.2.1:8080"
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Leap-Proxy", s.options.proxyKey)
	if s.throughHTTPS(req) {
		t.Fatal("accepted non-local peer")
	}
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Del("X-Leap-Proxy")
	if s.throughHTTPS(req) {
		t.Fatal("accepted spoofed protocol")
	}
	input["local_only"] = false
	input["current_password"] = "incorrect"
	save(403)
	input["current_password"] = ownerPass
	save(200)
	if !s.store.state.AdminHTTPS.Stealth {
		t.Fatal("not persisted")
	}
	raw, err := runtimeConfig(s.options, s.store.state)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(raw), `"handler":"leap_drop"`) != 2 {
		t.Fatal("missing port guard")
	}
	s.store.state.AdminHTTPS.LocalOnly = true
	req = httptest.NewRequest("DELETE", "http://127.0.0.1/api/admin-https", strings.NewReader(`{"previous":"panel.example.org","current_password":"test-owner-password"}`))
	req.RemoteAddr = "127.0.0.1:3030"
	req.Header.Set("Origin", "http://127.0.0.1")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", csrf)
	req.AddCookie(c)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != 409 {
		t.Fatal("domain removal allowed without alternate login", w.Code)
	}
}

// The container has its own disposable root CA trust store and no external
// network. Do not enroll a development CA in a developer's host keychain.
func TestProtectionLive(t *testing.T) {
	if os.Getenv("LEAP_ISOLATED_TLS") != "1" {
		t.Skip("requires a disposable offline Linux container")
	}
	dir := t.TempDir()
	opts := Options{DataDir: dir, AdminListen: ":18080", HTTPPort: 18081, HTTPSPort: 18443, AdminDomain: "panel.demo.localhost"}
	s, code, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	c, csrf := setup(t, s, code)
	listener, err := s.ListenAdmin()
	if err != nil {
		t.Fatal(err)
	}
	web := &http.Server{Handler: s.Handler()}
	go web.Serve(listener)
	defer func() { web.Close(); caddy.Stop(); s.Close() }()
	// No DNS or ACME traffic. The localhost certificate is issued by the container's Caddy CA.
	pki, err := caddy.ActiveContext().App("pki")
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(pki.(*caddypki.PKI).CAs["local"].RootCertificate())
	const endpoint = "https://panel.demo.localhost:18443"
	dial := func(source string) *http.Transport {
		return &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{RootCAs: roots}, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			_, port, _ := net.SplitHostPort(addr)
			return (&net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(source)}, Timeout: 3 * time.Second}).DialContext(ctx, "tcp4", "127.0.0.1:"+port)
		}}
	}
	allowed := dial("127.0.0.1")
	denied := dial("127.0.0.2")
	send := func(method, path, body string, status int) map[string]any {
		t.Helper()
		req, _ := http.NewRequest(method, endpoint+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", endpoint)
		req.Header.Set("X-CSRF-Token", csrf)
		if c != nil {
			req.AddCookie(c)
		}
		resp, e := allowed.RoundTrip(req)
		if e != nil {
			t.Fatal(e)
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != status {
			t.Fatal(path, resp.StatusCode, string(data))
		}
		if path == "/api/login" {
			c = resp.Cookies()[0]
		}
		var result map[string]any
		json.Unmarshal(data, &result)
		return result
	}
	time.Sleep(time.Second)
	body := func(stealth, local bool) string {
		return fmt.Sprintf(`{"domain":"panel.demo.localhost","stealth":%t,"local_only":%t,"allowed_ips":"127.0.0.1","current_password":%q}`, stealth, local, ownerPass)
	}
	send("PUT", "/api/admin-access", body(true, true), 403)
	c = nil
	csrf = send("POST", "/api/login", fmt.Sprintf(`{"password":%q}`, ownerPass), 200)["csrf"].(string)
	send("PUT", "/api/admin-access", body(true, true), 200)
	if listener.Addr().String() != "127.0.0.1:18080" {
		t.Fatal(listener.Addr())
	}
	send("GET", "/api/state", "", 200)
	for _, url := range []string{"http://panel.demo.localhost:18081/", endpoint + "/api/status"} {
		req, _ := http.NewRequest("GET", url, nil)
		req.Header.Set("X-Forwarded-For", "127.0.0.1")
		if resp, err := denied.RoundTrip(req); err == nil {
			resp.Body.Close()
			t.Fatalf("expected abort for %s, got %d", url, resp.StatusCode)
		}
	}
	if s.logs.denied.Load() != 2 {
		t.Fatalf("blocked=%d", s.logs.denied.Load())
	}
	for url, status := range map[string]int{"http://panel.demo.localhost:18081/": 308, "http://127.0.0.1:18080/api/status": 200, "http://unknown.example.org:18081/": 404} {
		req, _ := http.NewRequest("GET", url, nil)
		resp, e := allowed.RoundTrip(req)
		if e != nil {
			t.Fatal(e)
		}
		resp.Body.Close()
		if resp.StatusCode != status {
			t.Fatal(url, resp.StatusCode)
		}
	}
	send("PUT", "/api/admin-access", body(false, false), 200)
	if listener.Addr().(*net.TCPAddr).IP.IsLoopback() {
		t.Fatal("public port still closed")
	}
	send("GET", "/api/state", "", 200)
}

func TestProtectionPersistsAndOfflineRecovery(t *testing.T) {
	dir := t.TempDir()
	opts := Options{DataDir: dir, HTTPPort: 18081, HTTPSPort: 18443, AdminListen: ":18080"}
	s, code, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	s.apply = func(state) error { return nil }
	setup(t, s, code)
	v := s.store.state
	v.AdminHTTPS = adminHTTPS{Domain: "panel.example.org", AllowedIPs: "192.0.2.1", LocalOnly: true, Stealth: true}
	if err = s.commit(v); err != nil {
		t.Fatal(err)
	}
	sec := s.sec
	sec.Entry = "/protected"
	sec.Secret = "JBSWY3DPEHPK3PXP"
	if err = s.saveSecurity(sec); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, _, err = New(opts)
	if err != nil {
		t.Fatal(err)
	}
	if addr, domain := s.AdminEndpoints(); addr != "127.0.0.1:18080" || domain != v.AdminHTTPS.Domain || !s.store.state.AdminHTTPS.Stealth {
		t.Fatal("lost access policy on restart")
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if err = RestoreAdminPort(dir); err != nil {
		t.Fatal(err)
	}
	s, _, err = New(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if addr, domain := s.AdminEndpoints(); addr != ":18080" || domain != v.AdminHTTPS.Domain || s.store.state.AdminHTTPS.Stealth || s.store.state.AdminHTTPS.AllowedIPs != v.AdminHTTPS.AllowedIPs {
		t.Fatal("recovery changed domain or did not reset port")
	}
	if s.sec.Entry != sec.Entry || s.sec.Secret != sec.Secret || s.store.state.Password != v.Password {
		t.Fatal("offline recovery changed authentication")
	}
}
