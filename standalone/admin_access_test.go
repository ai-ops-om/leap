package standalone

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/caddyserver/caddy/v2"
)

func TestAdminPathGuard(t *testing.T) {
	s, code := newTestServer(t)
	cookie, csrf := setup(t, s, code)
	set := func(method, base, path, pass string) int {
		w, _ := call(t, s, method, base+"/api/admin-entry", map[string]string{"path": path, "current_password": pass}, cookie, csrf)
		return w.Code
	}
	for _, v := range []string{"/", "/bundle", "//evil.example", "/a/b/c/d", "/a?b=cdef", "/../admin"} {
		if set("PUT", "", v, ownerPass) != 400 {
			t.Fatal(v)
		}
	}
	const base = "/entry-982"
	if set("PUT", "", base, "wrong") != 403 || set("PUT", "", base, ownerPass) != 200 {
		t.Fatal("save entry")
	}
	for _, path := range []string{"/", "/api/status", "/api/state", "/api/login?x=private", "/bundle/console.js", base + "x/", base + "/wrong", base + "/api/../state", "/bad?q=private"} {
		for _, method := range []string{"GET", "POST"} {
			w, _ := call(t, s, method, path, map[string]string{"password": ownerPass}, cookie, csrf)
			if w.Code != 303 || w.Header().Get("Location") != "http://127.0.0.1/" || w.Header().Get("Referrer-Policy") != "no-referrer" || w.Body.Len() != 0 {
				t.Fatalf("wrong redirect %s %s %d", method, path, w.Code)
			}
		}
	}
	for path, status := range map[string]int{base: 302, base + "/": 200, base + "/api/status": 200, base + "/api/state": 401, base + "/favicon.svg": 200} {
		if w, _ := call(t, s, "GET", path, nil, nil, ""); w.Code != status {
			t.Fatalf("%s %d", path, w.Code)
		}
	}
	req := httptest.NewRequest("GET", "http://127.0.0.1:8080/api/status", nil)
	req.RemoteAddr = "127.0.0.1:20000"
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"setup_required":false}` {
		t.Fatal("loopback health")
	}
	req.Header.Set("X-Forwarded-For", "203.0.113.1")
	w = httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != 303 {
		t.Fatal("proxy health bypass")
	}
	if w, _ := call(t, s, "POST", base+"/api/login", map[string]string{"password": ownerPass}, nil, ""); w.Code != 200 {
		t.Fatal("login")
	}
	if err := s.readSecurity(); err != nil || s.sec.Entry != base {
		t.Fatal("entry persistence")
	}
	if set("PUT", base, "/changed-entry", ownerPass) != 200 {
		t.Fatal("rotate")
	}
	if w, _ := call(t, s, "GET", base+"/api/state", nil, cookie, ""); w.Code != 303 {
		t.Fatal("old path")
	}
	if set("DELETE", "/changed-entry", "", ownerPass) != 200 {
		t.Fatal("disable")
	}
	if w, _ := call(t, s, "GET", "/api/state", nil, cookie, ""); w.Code != 200 {
		t.Fatal("disabled")
	}
	for _, e := range s.readAudit(auditLimit) {
		raw, _ := json.Marshal(e)
		if strings.Contains(string(raw), base) {
			t.Fatal("entry leaked to audit")
		}
	}
}

func TestAdminDomainSettings(t *testing.T) {
	s, code := newTestServer(t)
	cookie, csrf := setup(t, s, code)
	s.options.HTTPOnly = false
	dns := &fakeDNS{zones: []Zone{{"owner", "example.org"}}}
	s.factory = func(Account) DNS { return dns }
	w, acct := verifiedCall(t, s, "POST", "/api/accounts", map[string]string{"name": "test", "provider": "cloudflare", "token": "fake"}, cookie, csrf)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	input := adminInput{AccountID: acct["account"].(map[string]any)["id"].(string), ZoneID: "owner", Domain: "admin.example.org", Prefix: "admin", AllowedIPs: "192.0.2.1, 2001:db8::1", credentials: credentials{Password: ownerPass}}
	save := func(in adminInput, want int) {
		t.Helper()
		w, _ := call(t, s, "PUT", "/api/admin-https", in, cookie, csrf)
		if w.Code != want {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
	}
	bad := input
	bad.ZoneID = "foreign"
	save(bad, 400)
	bad = input
	bad.Prefix = "admin.foo"
	bad.Domain = "admin.foo.example.org"
	save(bad, 400)
	bad = input
	bad.Domain = "admin.another.org"
	save(bad, 400)
	bad = input
	bad.AllowedIPs = "192.0.2.22"
	save(bad, 400)
	bad = input
	bad.Password = "wrong"
	save(bad, 403)
	dns.records = []record{{ID: "old", Name: input.Domain, Type: "A", Value: "203.0.113.101"}}
	save(input, 502)
	if len(dns.writes) != 0 {
		t.Fatal("overwrote existing DNS")
	}
	dns.records = nil
	save(input, 200)
	if len(dns.writes) != 1 || dns.writes[0].Name != input.Domain || dns.writes[0].Value != "203.0.113.99" {
		t.Fatal("DNS")
	}
	if s.adminDomain() != input.Domain {
		t.Fatal("not active")
	}
	input.Previous = input.Domain
	save(input, 200)
	if len(dns.writes) != 1 {
		t.Fatal("duplicate DNS")
	}
	raw, err := runtimeConfig(s.options, s.store.state)
	if err != nil {
		t.Fatal(err)
	}
	var cfg caddy.Config
	if err = json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if err = caddy.Validate(&cfg); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "remote_ip") || !strings.Contains(string(raw), "127.0.0.1:18080") {
		t.Fatal("missing proxy")
	}
	w, _ = call(t, s, "POST", "/api/sites", map[string]string{"domain": input.Domain}, cookie, csrf)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "管理后台") {
		t.Fatal("site conflict")
	}
	w, _ = call(t, s, "DELETE", "/api/admin-https", input, cookie, csrf)
	if w.Code != 200 || s.adminDomain() != "" || len(dns.records) != 1 {
		t.Fatal("disable domain")
	}
}

func TestAdminGatewayProxy(t *testing.T) {
	s, code := newTestServer(t)
	cookie, csrf := setup(t, s, code)
	console := httptest.NewServer(s.Handler())
	defer console.Close()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.options.AdminListen = console.Listener.Addr().String()
	s.options.HTTPPort = l.Addr().(*net.TCPAddr).Port
	l.Close()
	// Exercise the same proxy, matcher and entry gate locally without public ACME.
	s.options.AdminDomain = "admin.example.org"
	s.apply = s.applyGateway
	if err = s.StartGateway(); err != nil {
		t.Fatal(err)
	}
	defer caddy.Stop()
	w, _ := call(t, s, "PUT", "/api/admin-entry", map[string]string{"path": "/private-admin", "current_password": ownerPass}, cookie, csrf)
	if w.Code != 200 {
		t.Fatal("save entry")
	}
	for path, status := range map[string]int{"/": 303, "/private-admin/api/status": 200, "/private-admin/": 200} {
		req, _ := http.NewRequestWithContext(context.Background(), "GET", "http://"+l.Addr().String()+path, nil)
		req.Host = s.options.AdminDomain
		resp, e := http.DefaultTransport.RoundTrip(req)
		if e != nil {
			t.Fatal(e)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != status {
			t.Fatalf("GET %s: %d %s", path, resp.StatusCode, body)
		}
	}
	for _, row := range s.logs.requests.recent() {
		if strings.Contains(row.Path, "private-admin") {
			t.Fatal("entry leaked")
		}
	}
}

func TestEntryRecoveryAndLocalBackupSettings(t *testing.T) {
	dir := t.TempDir()
	opts := Options{DataDir: dir, AdminListen: "127.0.0.1:18080", HTTPPort: 18081, HTTPSPort: 18443}
	s, code, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	s.apply = func(state) error { return nil }
	cookie, csrf := setup(t, s, code)
	w, _ := call(t, s, "PUT", "/api/admin-entry", map[string]string{"path": "/secret-abc", "current_password": ownerPass}, cookie, csrf)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	next := copyState(s.store.state)
	next.AdminHTTPS = adminHTTPS{Domain: "panel.example.org", AllowedIPs: "192.0.2.1"}
	if err = s.commit(next); err != nil {
		t.Fatal(err)
	}
	blob, err := s.exportBackup("backup-password-123")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	path, err := ShowEntry(dir)
	if err != nil || path != "/secret-abc/" {
		t.Fatal("offline path")
	}
	restarted, _, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if restarted.adminDomain() != next.AdminHTTPS.Domain || restarted.sec.Entry != "/secret-abc" {
		t.Fatal("lost management configuration")
	}
	dest, code := newTestServer(t)
	setup(t, dest, code)
	dest.options.HTTPOnly = false
	dest.store.state.AdminHTTPS = adminHTTPS{Domain: "dest.example.net"}
	if err = dest.restoreBackup(blob, "backup-password-123"); err != nil {
		t.Fatal(err)
	}
	if dest.adminDomain() != "dest.example.net" || dest.sec.Entry != "" {
		t.Fatal("overwrote destination access")
	}
}
