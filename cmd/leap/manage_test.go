package main

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAllowIPArgs(t *testing.T) {
	for _, args := range [][]string{{"192.0.2.1", "--ttl", "30m"}, {"--ttl=30m", "192.0.2.1"}} {
		ip, d, err := ipArgs(args)
		if err != nil || ip != "192.0.2.1" || d != 30*time.Minute {
			t.Fatal("invalid ttl parse")
		}
	}
	for _, args := range [][]string{{""}, {"::1", "--ttl", "0s"}, {"::1", "--ttl=-1h"}, {"::1", "--ttl=800h"}, {"::1", "--ttl"}, {"1", "2"}, {"--bad"}} {
		if _, _, err := ipArgs(args); err == nil {
			t.Fatal(args)
		}
	}
	var out bytes.Buffer
	term := terminal{input: bufio.NewReader(strings.NewReader("8\nno\n0\n")), out: &out}
	if err := term.menu(); err != nil || !strings.Contains(out.String(), "已取消") {
		t.Fatal("unexpected reset")
	}
}
func TestBackupFileIsPrivate(t *testing.T) {
	file := filepath.Join(t.TempDir(), "test.gwb")
	if err := writeBackup(file, []byte("encrypted")); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("permissions")
	}
	if writeBackup(file, []byte("oops")) == nil {
		t.Fatal("overwrote backup")
	}
}
