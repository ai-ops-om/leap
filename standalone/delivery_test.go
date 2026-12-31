package standalone

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/mail"
	"strings"
	"testing"
	"time"
)

const fakeBot = "123456789:example-telegram-test-token-00001"

func sampleDelivery() deliveryInput {
	return deliveryInput{
		credentials: credentials{Password: ownerPass},
		BotToken:    fakeBot, SMTPPassword: "smtp-pass-test", BackupPassword: "test-backup-private",
		Options: deliveryOptions{Alerts: true, AlertID: "12345", Telegram: true, BackupID: "67890", At: "03:00", Email: true, Host: "smtp.example.com", Port: 465, Username: "sender@example.com", From: "sender@example.com", To: "recipient@example.com"},
	}
}

func TestDeliveryValidation(t *testing.T) {
	for _, change := range []func(*deliveryInput){
		func(i *deliveryInput) { i.Options.BackupID = "-101" },
		func(i *deliveryInput) { i.Options.AlertID = "@someone" },
		func(i *deliveryInput) { i.Options.At = "25:05" },
		func(i *deliveryInput) { i.Options.To = "x@y.com\r\nBcc:x@example.com" },
		func(i *deliveryInput) { i.Options.Port = 25 },
		func(i *deliveryInput) { i.BotToken = "bad/key" },
		func(i *deliveryInput) { i.BackupPassword = ownerPass },
		func(i *deliveryInput) { i.BackupPassword = "short" },
	} {
		in := sampleDelivery()
		change(&in)
		if _, err := (deliveryConfig{}).edited(in, time.Now()); err == nil {
			t.Fatal("invalid channel accepted")
		}
	}
}

func TestEncryptedScheduledDelivery(t *testing.T) {
	s, code := newTestServer(t)
	owner, csrf := setup(t, s, code)
	files := make(chan []byte, 4)
	s.jobs.telegram = func(_ context.Context, token, id, msg string, file []byte) error {
		if token != fakeBot || id != "67890" || !bytes.HasPrefix(file, backupMagic) {
			t.Error("unexpected Telegram delivery")
		}
		files <- file
		return errDelivery
	}
	s.jobs.email = func(_ context.Context, d deliveryConfig, text string, file []byte) error {
		if d.Options.To != "recipient@example.com" || d.SMTPPassword != "smtp-pass-test" {
			t.Error("unexpected mail config")
		}
		files <- file
		return nil
	}
	in := sampleDelivery()
	in.Password = "wrong"
	if w, _ := call(t, s, "POST", "/api/security/delivery", in, owner, csrf); w.Code != 403 {
		t.Fatal("unverified settings write")
	}
	in.Password = ownerPass
	w, _ := call(t, s, "POST", "/api/security/delivery", in, owner, csrf)
	if w.Code != 200 {
		t.Fatal("save", w.Code, w.Body.String())
	}
	for _, v := range []string{in.Password, in.BackupPassword, in.BotToken, in.SMTPPassword} {
		if strings.Contains(w.Body.String(), v) {
			t.Fatal("secret returned")
		}
	}
	now := time.Now().In(backupZone).AddDate(0, 0, 1)
	due := time.Date(now.Year(), now.Month(), now.Day(), 3, 0, 0, 0, backupZone)
	s.schedule(due.Add(-time.Minute))
	if len(files) != 0 {
		t.Fatal("ran early")
	}
	s.schedule(due)
	s.schedule(due.Add(time.Second))
	var file []byte
	for range 2 {
		select {
		case raw := <-files:
			if file != nil && !bytes.Equal(file, raw) {
				t.Fatal("delivery channels sent different snapshots")
			}
			file = raw
		case <-time.After(8 * time.Second):
			t.Fatal("missing attachment")
		}
	}
	for deadline := time.Now().Add(5 * time.Second); ; {
		s.mu.Lock()
		done := !s.jobs.running
		s.mu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("still running")
		}
		time.Sleep(5 * time.Millisecond)
	}
	s.schedule(due.Add(time.Minute))
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.jobs.running || len(files) != 0 || s.sec.Delivery.Results["telegram"].Success || !s.sec.Delivery.Results["email"].Success {
		t.Fatal("duplicate job or incorrect results")
	}
	target, newCode := newTestServer(t)
	setup(t, target, newCode)
	if err := target.restoreBackup(file, in.BackupPassword); err != nil {
		t.Fatal(err)
	}
	if target.sec.Delivery.enabled() || target.sec.Delivery.BotToken != "" {
		t.Fatal("local-only settings included in portable backup")
	}
}
func TestChannelPayloads(t *testing.T) {
	in := sampleDelivery()
	payload, err := encryptBackup(bytes.Repeat([]byte("test-site"), 30), in.BackupPassword)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.telegram.org" || r.Method != "POST" || !strings.HasSuffix(r.URL.Path, "/sendDocument") {
			t.Fatal("incorrect Telegram route")
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		f, h, err := r.FormFile("document")
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		file, _ := io.ReadAll(f)
		if !bytes.Equal(payload, file) || !strings.HasSuffix(h.Filename, ".gwb") || r.FormValue("chat_id") != in.Options.BackupID {
			t.Fatal("bad Telegram attachment")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
	})}
	if err = telegramRequest(context.Background(), client, in.BotToken, in.Options.BackupID, "backup", payload); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err = writeMail(&buf, in.Options, "leap 加密备份", payload); err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(&buf)
	if err != nil {
		t.Fatal(err)
	}
	_, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	reader := multipart.NewReader(msg.Body, params["boundary"])
	if _, err = reader.NextPart(); err != nil {
		t.Fatal(err)
	}
	part, err := reader.NextPart()
	if err != nil {
		t.Fatal(err)
	}
	file, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, part))
	if err != nil || !strings.HasSuffix(part.FileName(), ".gwb") || !bytes.Equal(file, payload) {
		t.Fatal("invalid mail attachment")
	}
	if writeMail(io.Discard, in.Options, "test", []byte("plain")) == nil {
		t.Fatal("plaintext allowed")
	}
}
