package standalone

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/netip"
	"net/smtp"
	"net/textproto"
	"strconv"
	"time"
)

var errDelivery = errors.New("发送未确认")

func attachmentName() string { return "leap-" + time.Now().UTC().Format("20060102-150405Z") + ".gwb" }

func sendTelegram(ctx context.Context, token, chatID, text string, backup []byte) error {
	return telegramRequest(ctx, &http.Client{Timeout: 90 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, token, chatID, text, backup)
}
func telegramRequest(ctx context.Context, client *http.Client, token, chatID, text string, backup []byte) error {
	if !botKey.MatchString(token) || !tgID.MatchString(chatID) {
		return errDelivery
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if form.WriteField("chat_id", chatID) != nil {
		return errDelivery
	}
	method := "sendMessage"
	if len(backup) > 0 {
		if !bytes.HasPrefix(backup, backupMagic) || len(backup) > backupLimit {
			return errDelivery
		}
		method = "sendDocument"
		if form.WriteField("caption", text) != nil {
			return errDelivery
		}
		part, err := form.CreateFormFile("document", attachmentName())
		if err != nil {
			return errDelivery
		}
		if _, err = part.Write(backup); err != nil {
			return errDelivery
		}
	} else if form.WriteField("text", text) != nil {
		return errDelivery
	}
	if form.Close() != nil {
		return errDelivery
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "https://api.telegram.org/bot"+token+"/"+method, &body)
	if err != nil {
		return errDelivery
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	resp, err := client.Do(req)
	// A transport error can include the token in the URL. Never log or expose it.
	if err != nil {
		return errDelivery
	}
	defer resp.Body.Close()
	var result struct{ OK bool }
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result) != nil || !result.OK {
		return errDelivery
	}
	return nil
}

func writeMail(out io.Writer, o deliveryOptions, text string, backup []byte) error {
	if !validEmail(o.From) || !validEmail(o.To) {
		return errDelivery
	}
	if len(backup) > 0 && (!bytes.HasPrefix(backup, backupMagic) || len(backup) > backupLimit) {
		return errDelivery
	}
	m := multipart.NewWriter(out)
	if _, err := fmt.Fprintf(out, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=%q\r\n\r\n", o.From, o.To, mime.BEncoding.Encode("utf-8", text), time.Now().Format(time.RFC1123Z), m.Boundary()); err != nil {
		return err
	}
	part, err := m.CreatePart(textproto.MIMEHeader{"Content-Type": {"text/plain; charset=UTF-8"}, "Content-Transfer-Encoding": {"base64"}})
	if err != nil {
		return err
	}
	if _, err = io.WriteString(part, base64.StdEncoding.EncodeToString([]byte(text))); err != nil {
		return err
	}
	if len(backup) > 0 {
		part, err = m.CreatePart(textproto.MIMEHeader{"Content-Type": {"application/octet-stream"}, "Content-Disposition": {fmt.Sprintf("attachment; filename=%q", attachmentName())}, "Content-Transfer-Encoding": {"base64"}})
		if err != nil {
			return err
		}
		var line [78]byte
		for len(backup) > 0 {
			n := min(57, len(backup))
			size := base64.StdEncoding.EncodedLen(n)
			base64.StdEncoding.Encode(line[:size], backup[:n])
			line[size] = '\r'
			line[size+1] = '\n'
			if _, err = part.Write(line[:size+2]); err != nil {
				return err
			}
			backup = backup[n:]
		}
	}
	return m.Close()
}

func sendEmail(parent context.Context, d deliveryConfig, text string, backup []byte) error {
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	o := d.Options
	if o.Port != 465 && o.Port != 587 {
		return errDelivery
	}
	// Resolve once and dial the validated address. Keep the DNS name for TLS.
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", o.Host)
	if err != nil {
		return errDelivery
	}
	var conn net.Conn
	for _, addr := range ips {
		ip := addr.Unmap()
		if !publicMailIP(ip) {
			continue
		}
		conn, err = (&net.Dialer{Timeout: 8 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), strconv.Itoa(o.Port)))
		if err == nil {
			break
		}
	}
	if conn == nil || err != nil {
		return errDelivery
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if conn.SetDeadline(deadline) != nil {
		return errDelivery
	}
	return submitMail(conn, &tls.Config{MinVersion: tls.VersionTLS12, ServerName: o.Host}, d, text, backup)
}

var sharedAddressRange = netip.MustParsePrefix("100.64.0.0/10")

func publicMailIP(ip netip.Addr) bool {
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() && !sharedAddressRange.Contains(ip)
}
func submitMail(conn net.Conn, cfg *tls.Config, d deliveryConfig, text string, backup []byte) error {
	o := d.Options
	if o.Port == 465 {
		conn = tls.Client(conn, cfg)
	}
	client, err := smtp.NewClient(conn, o.Host)
	if err != nil {
		return errDelivery
	}
	defer client.Close()
	if o.Port == 587 && client.StartTLS(cfg) != nil {
		return errDelivery
	}
	if _, ok := client.TLSConnectionState(); !ok {
		return errDelivery
	}
	if client.Auth(smtp.PlainAuth("", o.Username, d.SMTPPassword, o.Host)) != nil {
		return errDelivery
	}
	if client.Mail(o.From) != nil || client.Rcpt(o.To) != nil {
		return errDelivery
	}
	body, err := client.Data()
	if err != nil {
		return errDelivery
	}
	if writeMail(body, o, text, backup) != nil || body.Close() != nil {
		return errDelivery
	}
	_ = client.Quit()
	return nil
}
