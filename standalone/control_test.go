//go:build linux || darwin

package standalone

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestControlRecovery(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "leap-cli-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	o := Options{DataDir: dir, AdminListen: ":8080", HTTPPort: 80, HTTPSPort: 443, Version: "dev"}
	s, code, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	s.apply = func(state) error { return nil }
	setup(t, s, code)
	v := s.store.state
	v.AdminHTTPS = adminHTTPS{Domain: "admin.example.org", AllowedIPs: "192.0.2.1", LocalOnly: true, Stealth: true}
	if err = s.commit(v); err != nil {
		t.Fatal(err)
	}
	sec := s.sec
	sec.Entry = "/test-hidden"
	sec.Secret = "JBSWY3DPEHPK3PXP"
	_ = recoveryCodes(&sec)
	if err = s.saveSecurity(sec); err != nil {
		t.Fatal(err)
	}
	stop, err := s.StartControl()
	if err != nil {
		t.Fatal(err)
	}
	if f, e := os.Stat(controlPath(dir)); e != nil || f.Mode().Perm() != 0600 {
		t.Fatal("unexpected socket permissions")
	}
	if _, err = s.StartControl(); err == nil {
		t.Fatal("replaced live socket")
	}
	run := func(req LocalCommand) LocalResult {
		t.Helper()
		result, err := RunLocal(dir, req)
		if err != nil {
			t.Fatal(req.Action, err)
		}
		return result
	}
	if !strings.Contains(run(LocalCommand{Action: "url"}).Message, "https://admin.example.org/test-hidden/") {
		t.Fatal("missing entry")
	}
	s.apply = func(state) error { t.Error("reloaded gateway on whitelist change"); return nil }
	run(LocalCommand{Action: "allow-ip", IP: "198.51.100.14"})
	run(LocalCommand{Action: "allow-ip", IP: "::ffff:198.51.100.14"})
	run(LocalCommand{Action: "allow-ip", IP: "2001:db8::1", TTL: time.Hour})
	msg := run(LocalCommand{Action: "list-ips"}).Message
	if strings.Count(msg, "198.51.100.14") != 1 || !strings.Contains(msg, "2001:db8::1") || !strings.Contains(msg, "192.0.2.1") {
		t.Fatal(msg)
	}
	run(LocalCommand{Action: "remove-ip", IP: "192.0.2.1"})
	if _, err = RunLocal(dir, LocalCommand{Action: "remove-ip", IP: "198.51.100.14"}); err == nil {
		t.Fatal("removed last IP")
	}
	if addr, _ := s.AdminEndpoints(); addr != "127.0.0.1:8080" || !s.store.state.AdminHTTPS.Stealth {
		t.Fatal("weakened access policy")
	}
	run(LocalCommand{Action: "db-check"})
	run(LocalCommand{Action: "db-snapshot"})
	raw := run(LocalCommand{Action: "backup", Secret: "test-backup-passphrase"}).Backup
	if _, err = decryptBackup(raw, "test-backup-passphrase"); err != nil {
		t.Fatal(err)
	}
	run(LocalCommand{Action: "reset-password", Secret: "test-replacement-pass"})
	if len(s.sessions) != 0 || s.sec.Secret != sec.Secret {
		t.Fatal("password reset changed MFA or retained sessions")
	}
	run(LocalCommand{Action: "reset-mfa"})
	if len(s.sec.Recovery) > 0 || s.sec.Secret != "" {
		t.Fatal("MFA still active")
	}
	for _, a := range s.readAudit(auditLimit) {
		if strings.Contains(a.Object, "pass") || strings.Contains(a.Object, "/test-hidden") {
			t.Fatal("secret in audit")
		}
	}
	stop()
	if _, e := os.Lstat(controlPath(dir)); !os.IsNotExist(e) {
		t.Fatal("socket retained after stop")
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, _, err = New(o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.store.state.AdminHTTPS.AllowedIPs != "198.51.100.14" || !s.logs.rules.Load().allows("2001:db8::1", time.Now()) {
		t.Fatal("missing persisted grants")
	}
	req := httptest.NewRequest("POST", "http://127.0.0.1/test-hidden/api/login", strings.NewReader(`{"password":"test-replacement-pass"}`))
	req.Header.Set("Origin", "http://127.0.0.1")
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "127.0.0.1:8090"
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatal("replacement password failed")
	}
}

func TestAllowListAndWebConsistency(t *testing.T) {
	s, code := newTestServer(t)
	c, csrf := setup(t, s, code)
	s.options.HTTPOnly = false
	v := s.store.state
	v.AdminHTTPS = adminHTTPS{Domain: "panel.example.org", AllowedIPs: "192.0.2.1", Stealth: true}
	// Use the same public test login as in setup. Test the direct listener
	// policy with the public port enabled only within this HTTP test double.
	if err := s.commit(v); err != nil {
		t.Fatal(err)
	}
	data := map[string]any{"action": "allow-ip", "domain": v.AdminHTTPS.Domain, "ip": "192.0.2.2", "minutes": 30}
	if w, _ := call(t, s, "POST", "/api/admin-ips", data, c, csrf); w.Code != 428 {
		t.Fatal("browser omitted identity check")
	}
	if w, _ := verifiedCall(t, s, "POST", "/api/admin-ips", data, c, csrf); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	until := s.store.state.AdminGrants["192.0.2.2"]
	rules := s.logs.rules.Load()
	if !rules.allows("192.0.2.2", time.UnixMilli(until-1)) || rules.allows("192.0.2.2", time.UnixMilli(until)) {
		t.Fatal("expiry boundary")
	}
	matcher := adminIPMatcher{Instance: s.options.logKey}
	req := httptest.NewRequest("GET", "https://panel.example.org/", nil)
	req.RemoteAddr = "192.0.2.2:5000"
	req.Header.Set("X-Forwarded-For", "192.0.2.1")
	if !matcher.Match(req) {
		t.Fatal("live allow missing")
	}
	s.expireGrants(time.UnixMilli(until))
	if matcher.Match(req) {
		t.Fatal("forwarded IP overrode expired address")
	}
	if len(s.store.state.AdminGrants) != 0 {
		t.Fatal("expired record retained")
	}
	for _, ip := range []string{"", "0.0.0.0", "::", "invalid", "192.0.2.0/24", "[::1]:80", "ff00::", "192.0.2.2:8080", "::ffff:0.0.0.0", "1.2.3.4\n192.0.2.1"} {
		if _, err := canonicalAdminIP(ip); err == nil {
			t.Fatal(ip)
		}
	}
	if res := s.executeLocal(context.Background(), 0, LocalCommand{Action: "allow-ip", IP: "192.0.2.2"}); res.Error != "" {
		t.Fatal(res.Error)
	}
	if !matcher.Match(req) {
		t.Fatal("missing CLI address")
	}
	stale := map[string]any{"previous": "panel.example.org", "previous_ips": "192.0.2.1", "domain": "panel.example.org", "allowed_ips": "192.0.2.1", "current_password": ownerPass}
	if w, _ := call(t, s, "PUT", "/api/admin-https", stale, c, csrf); w.Code != 409 {
		t.Fatal("stale edit overwrote new IP")
	}
	data["action"] = "remove-ip"
	data["ip"] = "192.0.2.1"
	data["minutes"] = 0
	if w, _ := verifiedCall(t, s, "POST", "/api/admin-ips", data, c, csrf); w.Code != 409 {
		t.Fatal("browser removed own address")
	}
	data["ip"] = "192.0.2.2"
	if w, _ := verifiedCall(t, s, "POST", "/api/admin-ips", data, c, csrf); w.Code != 200 || matcher.Match(req) {
		t.Fatal("address still accepted")
	}
}

func TestControlPreservesOtherFiles(t *testing.T) {
	s, _ := newTestServer(t)
	file := filepath.Join(s.store.dir, "control.sock")
	if err := os.WriteFile(file, []byte("retain"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartControl(); err == nil {
		t.Fatal("overwrote file")
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "retain" {
		t.Fatal("lost original")
	}
}

func TestControlSSHAddress(t *testing.T) {
	s, code := newTestServer(t)
	s.options.HTTPOnly = false
	setup(t, s, code)
	next := s.store.state
	next.Settings.IPv4 = "1.1.1.1"
	next.AdminHTTPS = adminHTTPS{Domain: "panel.example.org", AllowedIPs: "192.0.2.1", LocalOnly: true, Stealth: true}
	if err := s.commit(next); err != nil {
		t.Fatal(err)
	}
	grant := func(ip string) LocalResult {
		return s.executeLocal(context.Background(), 0, LocalCommand{Action: "allow-ip", FromSSH: true, IP: ip})
	}
	for _, ip := range []string{"1.1.1.1", "::ffff:1.1.1.1", "127.0.0.1", "10.0.0.1", "not-an-ip"} {
		if grant(ip).Error == "" {
			t.Fatal("unsafe automatic grant", ip)
		}
	}
	if s.store.state.AdminHTTPS != next.AdminHTTPS {
		t.Fatal("rejected request changed access")
	}
	if grant("8.8.8.8").Error != "" || !s.logs.rules.Load().allows("8.8.8.8", time.Now()) {
		t.Fatal("valid client not authorized")
	}
	if !s.store.state.AdminHTTPS.LocalOnly || !s.store.state.AdminHTTPS.Stealth {
		t.Fatal("protection changed")
	}
	if !strings.Contains(s.readAudit(1)[0].Object, "SSH 自动识别") {
		t.Fatal("no SSH audit entry")
	}
}
