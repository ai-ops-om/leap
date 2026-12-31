package standalone

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

// Exercise authentication and delivery over a local encrypted SMTP conversation.
func TestSMTPEncryption(t *testing.T) {
	ca := httptest.NewTLSServer(nil)
	defer ca.Close()
	roots := x509.NewCertPool()
	roots.AddCert(ca.Certificate())
	for _, port := range []int{465, 587} {
		t.Run(fmt.Sprint(port), func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			received := make(chan []byte, 1)
			go func() {
				defer close(received)
				c, err := listener.Accept()
				if err != nil {
					return
				}
				defer c.Close()
				c.SetDeadline(time.Now().Add(6 * time.Second))
				tlsConfig := &tls.Config{Certificates: ca.TLS.Certificates, MinVersion: tls.VersionTLS12}
				if port == 465 {
					c = tls.Server(c, tlsConfig)
				}
				fmt.Fprint(c, "220 mail.example.test ESMTP\r\n")
				reader := textproto.NewReader(bufio.NewReader(c))
				for {
					line, err := reader.ReadLine()
					if err != nil {
						return
					}
					_, secure := c.(*tls.Conn)
					switch {
					case strings.HasPrefix(line, "EHLO"):
						if secure {
							fmt.Fprint(c, "250-test\r\n250 AUTH PLAIN\r\n")
						} else {
							fmt.Fprint(c, "250-test\r\n250 STARTTLS\r\n")
						}
					case line == "STARTTLS" && !secure:
						fmt.Fprint(c, "220 Ready\r\n")
						c = tls.Server(c, tlsConfig)
						reader = textproto.NewReader(bufio.NewReader(c))
					case !secure:
						t.Error("SMTP sent credentials before TLS")
						return
					case strings.HasPrefix(line, "AUTH PLAIN "):
						fmt.Fprint(c, "235 ok\r\n")
					case line == "DATA":
						fmt.Fprint(c, "354 go\r\n")
						msg, err := io.ReadAll(reader.DotReader())
						if err != nil {
							return
						}
						received <- msg
						fmt.Fprint(c, "250 delivered\r\n")
					case line == "QUIT":
						fmt.Fprint(c, "221 bye\r\n")
						return
					default:
						fmt.Fprint(c, "250 ok\r\n")
					}
				}
			}()
			conn, err := net.Dial("tcp", listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(8 * time.Second))
			d, err := (deliveryConfig{}).edited(sampleDelivery(), time.Now())
			if err != nil {
				t.Fatal(err)
			}
			d.Options.Host = "127.0.0.1"
			d.Options.Port = port
			b, err := encryptBackup([]byte("dummy"), d.BackupPassword)
			if err != nil {
				t.Fatal(err)
			}
			if err = submitMail(conn, &tls.Config{ServerName: "127.0.0.1", RootCAs: roots, MinVersion: tls.VersionTLS12}, d, "leap 加密备份", b); err != nil {
				t.Fatal(err)
			}
			msg := <-received
			if !bytes.Contains(msg, []byte(".gwb")) || bytes.Contains(msg, []byte(d.BackupPassword)) || bytes.Contains(msg, []byte(d.SMTPPassword)) {
				t.Fatal("invalid message")
			}
		})
	}
}
