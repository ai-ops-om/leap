package standalone

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type fakeDNS struct {
	zones   []Zone
	records []record
	writes  []record
	fail    bool
}

func (f *fakeDNS) Zones(context.Context) ([]Zone, error) { return f.zones, nil }
func (f *fakeDNS) Records(context.Context, Zone) ([]record, error) {
	return append([]record{}, f.records...), nil
}
func (f *fakeDNS) Put(_ context.Context, _ Zone, r record) (record, error) {
	f.writes = append(f.writes, r)
	r.ID = "record-1"
	found := false
	for i := range f.records {
		if f.records[i].ID == r.ID {
			f.records[i] = r
			found = true
		}
	}
	if !found {
		f.records = append(f.records, r)
	}
	return r, nil
}
func (f *fakeDNS) Delete(_ context.Context, _ Zone, r record) error {
	if f.fail {
		return errors.New("delete failed")
	}
	f.records = slices.DeleteFunc(f.records, func(row record) bool { return row.ID == r.ID })
	return nil
}
func newTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	s, code, err := New(Options{DataDir: t.TempDir(), AdminListen: "127.0.0.1:18080", HTTPPort: 18081, HTTPSPort: 18443, HTTPOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	s.apply = func(state) error { return nil }
	t.Cleanup(func() { s.Close() })
	return s, code
}
func call(t *testing.T, s *Server, method, path string, payload any, cookie *http.Cookie, csrf string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(payload)
	r := httptest.NewRequest(method, "http://console.local"+path, bytes.NewReader(b))
	r.RemoteAddr = "192.0.2.1:1234"
	r.Header.Set("Origin", "http://console.local")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-CSRF-Token", csrf)
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w, out
}

// Existing positive-path cases authorize the individual operation. call()
// deliberately remains a raw request for auth and negative-path tests.
func verifiedCall(t *testing.T, s *Server, method, path string, payload any, cookie *http.Cookie, csrf string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	fields := map[string]json.RawMessage{}
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil || json.Unmarshal(raw, &fields) != nil {
			t.Fatal("invalid operation data")
		}
	}
	fields["current_password"], _ = json.Marshal(ownerPass)
	return call(t, s, method, path, fields, cookie, csrf)
}
func setup(t *testing.T, s *Server, code string) (*http.Cookie, string) {
	t.Helper()
	w, out := call(t, s, "POST", "/api/setup", map[string]string{"code": code, "password": "test-owner-password", "ipv4": "203.0.113.99"}, nil, "")
	if w.Code != 200 {
		t.Fatal(w.Code, out)
	}
	return w.Result().Cookies()[0], out["csrf"].(string)
}
func TestOwnerSetupAuthenticationAndCSRF(t *testing.T) {
	s, code := newTestServer(t)
	w, _ := call(t, s, "GET", "/api/state", nil, nil, "")
	if w.Code != 401 {
		t.Fatal(w.Code)
	}
	w, _ = call(t, s, "POST", "/api/setup", map[string]string{"code": "wrong", "password": "long-test-password"}, nil, "")
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
	cookie, csrf := setup(t, s, code)
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatal("unsafe session cookie")
	}
	w, _ = verifiedCall(t, s, "PUT", "/api/settings", Settings{IPv4: "203.0.113.10"}, cookie, "")
	if w.Code != 403 {
		t.Fatal("missing CSRF accepted")
	}
	w, _ = verifiedCall(t, s, "PUT", "/api/settings", Settings{IPv4: "203.0.113.10"}, cookie, csrf)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w, _ = call(t, s, "POST", "/api/setup", map[string]string{"code": code, "password": "new-password-long"}, nil, "")
	if w.Code != 409 {
		t.Fatal("setup reopened")
	}
	if _, err := os.Stat(filepath.Join(s.store.dir, "setup-code")); !os.IsNotExist(err) {
		t.Fatal("setup code retained")
	}
}
func TestCrossOriginAndBruteForceAreRejected(t *testing.T) {
	s, code := newTestServer(t)
	cookie, csrf := setup(t, s, code)
	req := httptest.NewRequest("PUT", "http://console.local/api/settings", strings.NewReader(`{"ipv4":"203.0.113.10"}`))
	req.AddCookie(cookie)
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("X-CSRF-Token", csrf)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatal("cross origin accepted")
	}
	for range 10 {
		call(t, s, "POST", "/api/login", map[string]string{"password": "wrong"}, nil, "")
	}
	w, _ = call(t, s, "POST", "/api/login", map[string]string{"password": "test-owner-password"}, nil, "")
	if w.Code != 429 {
		t.Fatal("login not rate limited", w.Code)
	}
}
func TestDNSPlanLeavesOtherRecordsAndRefusesAmbiguity(t *testing.T) {
	site := Site{Domain: "go.example.com"}
	settings := Settings{IPv4: "203.0.113.10"}
	records := []record{{ID: "a", Name: site.Domain, Type: "A", Value: "203.0.113.9"}, {ID: "mx", Name: site.Domain, Type: "MX", Value: "mail.example.com"}, {ID: "other", Name: "other.example.com", Type: "A", Value: "203.0.113.9"}}
	plan, err := planRecords(site, settings, records)
	if err != nil || len(plan) != 1 || plan[0].ID != "a" {
		t.Fatal(plan, err)
	}
	for _, extra := range []record{{Name: site.Domain, Type: "CNAME", Value: "old.example.net"}, {Name: site.Domain, Type: "A", Value: "203.0.113.20"}, {Name: site.Domain, Type: "AAAA", Value: "2001:db8::1"}} {
		if _, err = planRecords(site, settings, append(records, extra)); err == nil {
			t.Fatal("conflicting records accepted", extra)
		}
	}
	if records[0].Value != "203.0.113.9" {
		t.Fatal("source mutated")
	}
}
func TestSiteCreationSyncAndCredentialSecrecy(t *testing.T) {
	s, code := newTestServer(t)
	cookie, csrf := setup(t, s, code)
	driver := &fakeDNS{zones: []Zone{{ID: "zone", Name: "example.com"}}}
	s.factory = func(a Account) DNS {
		if a.Secret != "provider-token" {
			t.Errorf("decryption failed")
		}
		return driver
	}
	w, out := verifiedCall(t, s, "POST", "/api/accounts", map[string]string{"name": "My account", "provider": "cloudflare", "token": "provider-token"}, cookie, csrf)
	if w.Code != 200 {
		t.Fatal(w.Code, out)
	}
	account := out["account"].(map[string]any)
	id := account["id"].(string)
	if strings.Contains(w.Body.String(), "sealed") || strings.Contains(w.Body.String(), "provider-token") {
		t.Fatal("credential leaked")
	}
	verifiedCall(t, s, "PUT", "/api/settings", Settings{IPv4: "203.0.113.10"}, cookie, csrf)
	w, out = verifiedCall(t, s, "POST", "/api/sites", map[string]any{"domain": "go.example.com", "target": "https://target.example.org/start", "account_id": id, "zone": Zone{ID: "zone", Name: "forged.example"}, "enabled": true, "code": 302}, cookie, csrf)
	if w.Code != 200 || out["dns_status"] != "ready" || len(driver.writes) != 1 {
		t.Fatal(w.Code, out, driver.writes)
	}
	w, out = call(t, s, "GET", "/api/state", nil, cookie, "")
	if strings.Contains(w.Body.String(), "provider-token") || strings.Contains(w.Body.String(), "sealed") {
		t.Fatal("state leaks secrets")
	}
	siteID := s.store.state.Sites[0].ID
	w, out = verifiedCall(t, s, "POST", "/api/sites/"+siteID+"/sync", map[string]any{}, cookie, csrf)
	if w.Code != 200 || len(driver.writes) != 1 {
		t.Fatal("retry duplicated record", out)
	}
	w, _ = verifiedCall(t, s, "DELETE", "/api/accounts/"+id, nil, cookie, csrf)
	if w.Code != 409 {
		t.Fatal("referenced account deleted")
	}
	w, _ = verifiedCall(t, s, "DELETE", "/api/sites/"+siteID, nil, cookie, csrf)
	if w.Code != 200 || len(driver.records) != 0 {
		t.Fatal("site removal did not clean managed DNS")
	}
}
func TestEncryptedBackupRestoresCredentialsAndKeepsDestinationIP(t *testing.T) {
	source, code := newTestServer(t)
	setup(t, source, code)
	next := copyState(source.store.state)
	next.Settings = Settings{IPv4: "203.0.113.5"}
	next.Accounts = []Account{{ID: "account", Name: "DNS", Provider: "cloudflare", Sealed: source.store.seal("account", "very-private-token")}}
	next.Sites = []Site{{ID: "site", Domain: "go.example.com", Target: "https://target.example.org", Enabled: true, DNSStatus: "ready", AccountID: "account", Zone: Zone{ID: "zone", Name: "example.com"}}}
	if err := source.store.save(next); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(source.store.dir, "certificates", "acme"), 0700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(source.store.dir, "certificates", "acme", "cert.key"), []byte("certificate-private-key"), 0600)
	raw, err := source.exportBackup("backup-password-long")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("very-private-token")) || bytes.Contains(raw, []byte("go.example.com")) {
		t.Fatal("backup not encrypted")
	}
	target, targetCode := newTestServer(t)
	setup(t, target, targetCode)
	originalPassword := target.store.state.Password
	if err = target.restoreBackup(raw, "wrong-password-long"); err == nil {
		t.Fatal("wrong password accepted")
	}
	if err = target.restoreBackup(raw, "backup-password-long"); err != nil {
		t.Fatal(err)
	}
	a, err := target.account("account")
	if err != nil || a.Secret != "very-private-token" {
		t.Fatal("credentials lost", err)
	}
	if target.store.state.Settings.IPv4 != "203.0.113.99" || target.store.state.Sites[0].DNSStatus != "pending" {
		t.Fatal("old machine IP activated")
	}
	cert, err := os.ReadFile(filepath.Join(target.store.dir, target.store.state.certificateDir(), "acme", "cert.key"))
	if err != nil || string(cert) != "certificate-private-key" {
		t.Fatal("certificate lost", err)
	}
	if target.store.state.Password != originalPassword {
		t.Fatal("existing owner overwritten")
	}
}
func TestRestoreRequiresAuthenticatedOwner(t *testing.T) {
	source, code := newTestServer(t)
	setup(t, source, code)
	raw, err := source.exportBackup("backup-password-long")
	if err != nil {
		t.Fatal(err)
	}
	target, newCode := newTestServer(t)
	upload := func(cookie *http.Cookie, csrf, confirm, password string) int {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		form.WriteField("code", newCode)
		form.WriteField("backup_password", "backup-password-long")
		form.WriteField("current_password", password)
		form.WriteField("confirm", confirm)
		file, _ := form.CreateFormFile("backup", "backup.gwb")
		file.Write(raw)
		form.Close()
		req := httptest.NewRequest("POST", "http://console.local/api/restore", &body)
		req.Header.Set("Origin", "http://console.local")
		req.Header.Set("Content-Type", form.FormDataContentType())
		req.Header.Set("X-CSRF-Token", csrf)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		req.RemoteAddr = "192.0.2.2:1234"
		w := httptest.NewRecorder()
		target.Handler().ServeHTTP(w, req)
		return w.Code
	}
	const pass = "test-owner-password"
	if upload(nil, "", "replace", pass) != 401 {
		t.Fatal("pre-setup restore")
	}
	cookie, csrf := setup(t, target, newCode)
	if upload(cookie, "", "replace", pass) != 403 || upload(cookie, csrf, "", pass) != 400 || upload(cookie, csrf, "replace", "wrong") != 403 {
		t.Fatal("missing restore protection")
	}
	next := copyState(target.store.state)
	next.Accounts = []Account{{ID: "old", Provider: "cloudflare", Sealed: target.store.seal("old", "test-secret")}}
	if err = target.store.save(next); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(target.store.dir, next.certificateDir())
	if err = os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "old.key"), []byte("kept"), 0600); err != nil {
		t.Fatal(err)
	}
	target.apply = func(state) error { return errors.New("test reload failure") }
	if upload(cookie, csrf, "replace", pass) != 400 || len(target.store.state.Accounts) != 1 {
		t.Fatal("failed restore overwrote active config")
	}
	if _, err = os.Stat(filepath.Join(root, "old.key")); err != nil {
		t.Fatal("old certificates were not retained")
	}
	target.apply = func(state) error { return nil }
	if upload(cookie, csrf, "replace", pass) != 200 || len(target.store.state.Accounts) != 0 {
		t.Fatal("failed to replace configuration")
	}
	if w, _ := call(t, target, "GET", "/api/state", nil, cookie, csrf); w.Code != 401 {
		t.Fatal("old session still active")
	}
}
func TestRestoreRejectsTraversalAndTampering(t *testing.T) {
	s, code := newTestServer(t)
	setup(t, s, code)
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	entry, _ := writer.Create("certificates/../../escape")
	entry.Write([]byte("bad"))
	writer.Close()
	raw, _ := encryptBackup(buffer.Bytes(), "backup-password-long")
	if err := s.restoreBackup(raw, "backup-password-long"); err == nil {
		t.Fatal("traversal accepted")
	}
	raw[len(raw)-1] ^= 1
	if _, err := decryptBackup(raw, "backup-password-long"); err == nil {
		t.Fatal("tampering accepted")
	}
}
func TestProviderHTTPUsesFixedEndpointAndDoesNotEchoSecrets(t *testing.T) {
	p := &provider{kind: "cloudflare", secret: "secret-token", client: &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.cloudflare.com" || req.Header.Get("Authorization") != "Bearer secret-token" {
			t.Error("wrong endpoint")
		}
		return &http.Response{StatusCode: 403, Body: io.NopCloser(strings.NewReader("secret-token rejected")), Header: http.Header{}}, nil
	})}}
	_, err := p.Zones(context.Background())
	if err == nil || strings.Contains(err.Error(), "secret-token") {
		t.Fatal("provider error leaked credential", err)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestCaddyConfigAndRedirectDoNotExposeManagement(t *testing.T) {
	o := Options{DataDir: t.TempDir(), AdminListen: "127.0.0.1:18080", HTTPPort: 18081, HTTPSPort: 18443, HTTPOnly: true}
	value := state{Sites: []Site{{Domain: "go.example.com", Target: "https://target.example.org", Enabled: true, DNSStatus: "ready"}, {Domain: "pending.example.com", Enabled: true, DNSStatus: "pending"}}}
	raw, err := runtimeConfig(o, value)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("pending.example.com")) || bytes.Contains(raw, []byte("18080")) {
		t.Fatal("pending domain or console routed")
	}
	if !bytes.Contains(raw, []byte(`"handler":"gateway"`)) || !bytes.Contains(raw, []byte(`"handler":"rate_limit"`)) || bytes.Contains(raw, []byte("target.example.org")) {
		t.Fatalf("unexpected gateway config: %s", raw)
	}
}
func TestInvalidDomainsTargetsAndIPs(t *testing.T) {
	for _, v := range []string{"http://example.com/a", "a..com", "*.example.com", "127.0.0.1", "localhost"} {
		if _, err := normalizeDomain(v); err == nil {
			t.Fatal(v)
		}
	}
	domain, err := normalizeDomain("Go.Example.COM.")
	if err != nil || domain != "go.example.com" {
		t.Fatal(domain, err)
	}
	for _, v := range []string{"javascript:alert(1)", "https://u:p@example.org", "https://go.example.com/path", "https://example.org/{x}"} {
		if _, err := normalizeTarget(v, domain); err == nil {
			t.Fatal(v)
		}
	}
	if _, err := validateSettings(Settings{IPv4: "::1"}); err == nil {
		t.Fatal("wrong IP family")
	}
}

func TestBootstrapCodeSurvivesRestartAndCopiedWhitespace(t *testing.T) {
	opts := Options{DataDir: t.TempDir(), AdminListen: "127.0.0.1:18080", HTTPPort: 18081, HTTPSPort: 18443, HTTPOnly: true}
	start := func() (*Server, string) {
		s, code, err := New(opts)
		if err != nil {
			t.Fatal(err)
		}
		s.apply = func(state) error { return nil }
		return s, code
	}
	s, first := start()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, second := start()
	if first != second || !s.validSetupCode(" \t"+second+"\r\n") {
		t.Fatal("restart lost setup code")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	badCode := randomID(24)
	if err := os.WriteFile(filepath.Join(opts.DataDir, "setup-code"), []byte(badCode), 0600); err != nil {
		t.Fatal(err)
	}
	s, fresh := start()
	if fresh == badCode || s.validSetupCode(badCode) || !s.validSetupCode(fresh) {
		t.Fatal("bootstrap file did not match stored code")
	}
	setup(t, s, "  "+fresh+"\n")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, code := start()
	defer s.Close()
	if code != "" || s.validSetupCode(fresh) {
		t.Fatal("initialized owner can be claimed again")
	}
}

func TestSetupIP(t *testing.T) {
	s, code := newTestServer(t)
	s.discovery = func(context.Context) (Settings, error) { return Settings{IPv4: "203.0.113.1"}, nil }
	discover := func(code string) int {
		w, _ := call(t, s, "POST", "/api/setup/discover", map[string]string{"code": code}, nil, "")
		return w.Code
	}
	if discover("wrong") != 403 || discover(code) != 200 {
		t.Fatal("discovery needs a valid setup code")
	}
	for _, ip := range []string{"", "invalid", "127.0.0.1"} {
		w, _ := call(t, s, "POST", "/api/setup", map[string]string{"code": code, "password": "test-owner-password", "ipv4": ip}, nil, "")
		if w.Code != 400 || s.store.state.Password != "" {
			t.Fatal("invalid IP completed setup")
		}
	}
	w, _ := call(t, s, "POST", "/api/setup", map[string]string{"code": code, "password": "test-owner-password", "ipv6": "2001:db8::1"}, nil, "")
	if w.Code != 200 || s.store.state.Settings.IPv6 != "2001:db8::1" || discover(code) != 409 {
		t.Fatal("IPv6 setup failed")
	}
}
