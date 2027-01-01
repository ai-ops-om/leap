package main

import (
	"bytes"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestSSHSource(t *testing.T) {
	for _, tc := range []struct{ connection, client, want string }{
		{"8.8.8.8 12345 10.0.0.1 22", "8.8.8.8 12345 22", "8.8.8.8"},
		{"::ffff:8.8.8.8 12345 10.0.0.1 22", "8.8.8.8 12345 22", "8.8.8.8"},
		{"2606:4700:4700::1111 32100 2001:db8::2 2200", "", "2606:4700:4700::1111"},
		{"", "1.1.1.1 33001 22", "1.1.1.1"},
		{"8.8.8.8 12345 10.0.0.1 22", "1.1.1.1 12345 22", ""},
		{"8.8.8.8 12345 10.0.0.1 22", "8.8.8.8 11111 22", ""},
		{"8.8.8.8 12345 8.8.8.8 22", "", ""},
		{"8.8.8.8 0 10.0.0.1 22", "", ""},
		{"8.8.8.8 23 not-an-address 22", "", ""},
		{"8.8.8.8 12345 10.0.0.1 65536", "", ""},
		{"", "8.8.8.8 111 -2", ""},
		{"bad", "8.8.8.8 12345 22", ""},
		{"10.0.0.2 123 1.1.1.1 22", "", ""},
		{"", "::ffff:127.0.0.1 101 22", ""},
		{"", "100.64.0.2 900 22", ""},
		{"", "fe80::1%eth0 20340 22", ""},
		{"", "192.0.2.3 102 22", ""},
	} {
		got, err := detectSSH(tc.connection, tc.client, func() (netip.Addr, error) {
			t.Fatal("should not use logind when SSH data is present")
			return netip.Addr{}, errSSHSource
		})
		if got != tc.want || (err == nil) != (tc.want != "") {
			t.Errorf("%q / %q: %s %v", tc.connection, tc.client, got, err)
		}
	}
}

func TestLogindSSHOnly(t *testing.T) {
	valid := "Active=yes\nRemoteHost=8.8.8.8\nRemote=yes\nService=sshd\n"
	for _, data := range []string{valid, "", strings.ReplaceAll(valid, "Active=yes", "Active=no"), strings.ReplaceAll(valid, "Remote=yes", "Remote=no"), strings.ReplaceAll(valid, "sshd", "login"), strings.ReplaceAll(valid, "8.8.8.8", "private.example"), strings.ReplaceAll(valid, "8.8.8.8", "127.0.0.1"), valid + "RemoteHost=1.1.1.1"} {
		got, err := detectSSH("", "", func() (netip.Addr, error) { return sessionAddress(data) })
		if data == valid && (err != nil || got != "8.8.8.8") || data != valid && (err == nil || got != "") {
			t.Fatal(data, got, err)
		}
	}
}

func TestSSHAutomaticGrantOnly(t *testing.T) {
	t.Setenv("SSH_CONNECTION", "8.8.8.8 32415 10.0.0.2 22")
	t.Setenv("SSH_CLIENT", "")
	var out bytes.Buffer
	cli := terminal{out: &out, dir: t.TempDir()}
	for _, args := range [][]string{nil, {"--ttl", "30m"}, {"--ttl=2h"}} {
		out.Reset()
		if err := cli.run("allow-ip", args); err == nil || !strings.Contains(out.String(), "8.8.8.8") {
			t.Fatal("expected automatic source and no running service", out.String(), err)
		}
	}
	ip, ttl, err := ipArgs([]string{"--ttl", "30m"})
	if err != nil || ip != "" || ttl != 30*time.Minute {
		t.Fatal("temporary implicit address")
	}
	out.Reset()
	if err = cli.run("remove-ip", nil); err == nil || out.Len() != 0 {
		t.Fatal("removal must stay explicit")
	}
	t.Setenv("SSH_CONNECTION", "10.0.0.3 1234 10.0.0.2 22")
	if err = cli.run("allow-ip", nil); err != errSSHSource {
		t.Fatal(err)
	}
	if err = cli.run("allow-ip", []string{"192.168.0.1"}); err == nil || err == errSSHSource || out.Len() != 0 {
		t.Fatal("explicit IP must not trigger auto-detection")
	}
}
