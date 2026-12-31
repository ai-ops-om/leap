package standalone

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/pquerna/otp/totp"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const ownerPass = "test-owner-password"

func TestFactorSessionsAndRecovery(t *testing.T) {
	s, code := newTestServer(t)
	initial, csrf := setup(t, s, code)
	const root = "/api/security/"
	input := map[string]string{"current_password": ownerPass}
	if w, _ := call(t, s, "POST", root+"enroll", input, initial, ""); w.Code != 403 {
		t.Fatal("no csrf")
	}
	w, result := call(t, s, "POST", root+"enroll", input, initial, csrf)
	if w.Code != 200 || !strings.HasPrefix(result["qr"].(string), "data:image/png;base64,") {
		t.Fatal("enroll")
	}
	secret := result["secret"].(string)
	otp, _ := totp.GenerateCode(secret, time.Now())
	w, result = call(t, s, "POST", root+"enable", map[string]string{"code": otp}, initial, csrf)
	if w.Code != 200 || len(result["codes"].([]any)) != 8 {
		t.Fatal("enable")
	}
	recovery := result["codes"].([]any)
	first := recovery[0].(string)
	if w, _ = call(t, s, "GET", "/api/state", nil, initial, csrf); w.Code != 401 {
		t.Fatal("old cookie survived enrollment")
	}
	owner := s.store.state.Password
	if strings.Contains(owner, secret) {
		t.Fatal("plaintext secret")
	}
	w, result = call(t, s, "POST", "/api/login", map[string]string{"password": ownerPass}, nil, "")
	if w.Code != 202 || len(w.Result().Cookies()) != 0 || result["requires_otp"] != true {
		t.Fatal("password alone established session")
	}
	login := func(otp string) (*http.Cookie, string) {
		w, r := call(t, s, "POST", "/api/login", map[string]string{"password": ownerPass, "otp": otp}, nil, "")
		if w.Code == 401 {
			return nil, ""
		}
		if w.Code != 200 {
			t.Fatal("unexpected login status", w.Code)
		}
		return w.Result().Cookies()[0], r["csrf"].(string)
	}
	if c, _ := login(otp); c != nil {
		t.Fatal("enrollment code reused")
	}
	a, ac := login(first)
	if a == nil {
		t.Fatal("recovery code rejected")
	}
	if c, _ := login(first); c != nil {
		t.Fatal("recovery code replay")
	}
	b, bc := login(recovery[1].(string))
	if b == nil {
		t.Fatal("second session")
	}
	w, result = call(t, s, "GET", root[:len(root)-1], nil, b, bc)
	if w.Code != 200 || result["remaining"] != float64(6) || len(result["devices"].([]any)) != 3 {
		t.Fatal("device state")
	}
	for _, v := range []string{secret, first, a.Value, b.Value, ac, bc, ownerPass} {
		if strings.Contains(w.Body.String(), v) {
			t.Fatal("security response exposed secret")
		}
	}
	id := s.sessions[a.Value].ID
	if w, _ = call(t, s, "POST", root+"revoke", map[string]string{"id": id}, b, bc); w.Code != 200 {
		t.Fatal("revoke failed")
	}
	if w, _ = call(t, s, "GET", "/api/state", nil, a, ac); w.Code != 401 {
		t.Fatal("revoked session active")
	}
	if w, _ = call(t, s, "POST", root+"revoke", map[string]string{"id": "others"}, b, bc); w.Code != 200 || len(s.sessions) != 1 {
		t.Fatal("revoke others")
	}
	if w, _ = call(t, s, "POST", "/api/backup", map[string]string{"password": "backup-password-long", "current_password": ownerPass}, b, bc); w.Code != 403 {
		t.Fatal("backup missing OTP")
	}
	w, _ = call(t, s, "POST", "/api/backup", map[string]string{"password": "backup-password-long", "current_password": ownerPass, "otp": recovery[2].(string)}, b, bc)
	if w.Code != 200 {
		t.Fatal("authenticated backup failed", w.Code)
	}
	raw, err := decryptBackup(w.Body.Bytes(), "backup-password-long")
	if err != nil || bytes.Contains(raw, []byte(secret)) {
		t.Fatal("backup content invalid")
	}
	w, _ = call(t, s, "GET", root+"audit", nil, b, bc)
	for _, v := range []string{secret, first, a.Value, b.Value, ac, bc, ownerPass} {
		if strings.Contains(w.Body.String(), v) {
			t.Fatal("audit exposed secret")
		}
	}
	if !strings.Contains(w.Body.String(), "强制下线") || !strings.Contains(w.Body.String(), "一次性恢复码") {
		t.Fatal("incomplete audit")
	}
	input["otp"] = recovery[3].(string)
	w, result = call(t, s, "POST", root+"regenerate", input, b, bc)
	if w.Code != 200 {
		t.Fatal("regenerate")
	}
	if c, _ := login(recovery[4].(string)); c != nil {
		t.Fatal("old recovery code valid")
	}
	input["otp"] = result["codes"].([]any)[0].(string)
	w, _ = call(t, s, "POST", root+"disable", input, w.Result().Cookies()[0], result["csrf"].(string))
	if w.Code != 200 || s.sec.Secret != "" || len(s.sec.Recovery) != 0 {
		t.Fatal("disable failed")
	}
	if c, _ := login(""); c == nil {
		t.Fatal("password login after disable")
	}
}

func TestLoginAlertAndPersistence(t *testing.T) {
	s, code := newTestServer(t)
	a, csrf := setup(t, s, code)
	sent := make(chan string, 2)
	s.jobs.telegram = func(_ context.Context, token, id, msg string, backup []byte) error { sent <- msg; return nil }
	settings := s.sec
	settings.Delivery = deliveryConfig{BotToken: fakeBot, Options: deliveryOptions{Alerts: true, AlertID: "12345"}}
	if err := s.saveSecurity(settings); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		call(t, s, "POST", "/api/login", map[string]string{"password": "invalid-sensitive-text"}, nil, "")
	}
	select {
	case msg := <-sent:
		if !strings.Contains(msg, "连续登录失败") || strings.Contains(msg, "invalid-sensitive-text") {
			t.Fatal("unsafe notify")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no alert")
	}
	w, response := call(t, s, "GET", "/api/security/audit", nil, a, csrf)
	if w.Code != 200 || response["unread"] != float64(1) || strings.Contains(w.Body.String(), fakeBot) {
		t.Fatal("alert count")
	}
	w, _ = call(t, s, "POST", "/api/security/read", map[string]any{"id": response["last_alert"]}, a, csrf)
	if w.Code != 200 {
		t.Fatal("acknowledge")
	}
	s.mu.Lock()
	s.sec = securityState{}
	if err := s.readSecurity(); err != nil || s.sec.Delivery.BotToken != fakeBot || s.sec.ReadThrough == 0 {
		t.Fatal("security not persisted")
	}
	s.mu.Unlock()
}

func TestSecuritySurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	opts := Options{DataDir: dir, AdminListen: ":18080", HTTPPort: 18081, HTTPSPort: 18443, HTTPOnly: true}
	s, code, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	s.apply = func(state) error { return nil }
	setup(t, s, code)
	key, _ := totp.Generate(totp.GenerateOpts{Issuer: "leap", AccountName: "admin"})
	next := s.sec
	next.Secret = key.Secret()
	next.Delivery.BotToken = fakeBot
	codes := recoveryCodes(&next)
	if err = s.saveSecurity(next); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := os.ReadFile(filepath.Join(dir, "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{key.Secret(), codes[0], fakeBot} {
		if bytes.Contains(db, []byte(v)) {
			t.Fatal("secret not sealed")
		}
	}
	s, _, err = New(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if len(s.sessions) != 0 || s.sec.Secret != key.Secret() || len(s.readAudit(50)) == 0 {
		t.Fatal("security state lost")
	}
	now := time.Now()
	otp, _ := totp.GenerateCode(key.Secret(), now)
	w, _ := call(t, s, "POST", "/api/login", map[string]string{"password": ownerPass, "otp": otp}, nil, "")
	if w.Code != 200 {
		t.Fatal("authenticator login failed")
	}
	w, _ = call(t, s, "POST", "/api/login", map[string]string{"password": ownerPass, "otp": otp}, nil, "")
	if w.Code != 401 {
		t.Fatal("otp replay")
	}
	raw, _ := json.Marshal(s.readAudit(10))
	if bytes.Contains(raw, []byte(key.Secret())) {
		t.Fatal("secret in audit")
	}
}

func TestDeviceRecognitionAndRevokeAll(t *testing.T) {
	s, code := newTestServer(t)
	w, _ := call(t, s, "POST", "/api/setup", map[string]string{"code": code, "password": ownerPass, "ipv4": "203.0.113.1"}, nil, "")
	var client *http.Cookie
	for _, cookie := range w.Result().Cookies() {
		if cookie.Name == "leap_device" {
			client = cookie
		}
	}
	if client == nil || !client.HttpOnly {
		t.Fatal("missing device cookie")
	}
	w, result := call(t, s, "POST", "/api/login", map[string]string{"password": ownerPass}, client, "")
	if w.Code != 200 || s.unread != 0 {
		t.Fatal("recognized login raised alert")
	}
	req := httptest.NewRequest("POST", "http://console.local/api/login", strings.NewReader(`{"password":"test-owner-password"}`))
	req.AddCookie(client)
	req.Header.Set("Origin", "http://console.local")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-For", "192.0.2.1")
	req.RemoteAddr = "192.0.2.9:4321"
	resp := httptest.NewRecorder()
	s.Handler().ServeHTTP(resp, req)
	if resp.Code != 200 || s.unread != 1 {
		t.Fatal("changed IP was not detected")
	}
	session := w.Result().Cookies()[0]
	if w, _ = call(t, s, "POST", "/api/security/revoke", map[string]string{"id": "all"}, session, result["csrf"].(string)); w.Code != 200 || len(s.sessions) != 0 {
		t.Fatal("could not revoke all")
	}
	if w, _ = call(t, s, "GET", "/api/state", nil, session, ""); w.Code != 401 {
		t.Fatal("revoked current cookie survived")
	}
}
