package main

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/ai-ops-om/leap/standalone"
)

var errSSHSource = errors.New("无法确认当前 SSH 登录的公网 IP，未修改白名单。请在直接 SSH 会话中重试，或使用 leap allow-ip <IP>")

// OpenSSH sets SSH_CONNECTION to "client-ip client-port server-ip server-port"
// and SSH_CLIENT to "client-ip client-port server-port". Only use the client.
func parseSSH(raw string, withServer bool) (netip.Addr, uint16, uint16, error) {
	parts := strings.Fields(raw)
	if (withServer && len(parts) != 4) || (!withServer && len(parts) != 3) {
		return netip.Addr{}, 0, 0, errSSHSource
	}
	addr, err := netip.ParseAddr(parts[0])
	if err != nil || addr.Zone() != "" {
		return netip.Addr{}, 0, 0, errSSHSource
	}
	addr = addr.Unmap()
	if withServer {
		server, err := netip.ParseAddr(parts[2])
		if err != nil || server.Unmap() == addr {
			return netip.Addr{}, 0, 0, errSSHSource
		}
	}
	from, err1 := strconv.ParseUint(parts[1], 10, 16)
	to, err2 := strconv.ParseUint(parts[len(parts)-1], 10, 16)
	if err1 != nil || err2 != nil || from == 0 || to == 0 {
		return netip.Addr{}, 0, 0, errSSHSource
	}
	return addr, uint16(from), uint16(to), nil
}

func sessionAddress(properties string) (netip.Addr, error) {
	fields := map[string]string{}
	for _, line := range strings.Split(properties, "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if _, exists := fields[key]; exists {
			return netip.Addr{}, errSSHSource
		}
		fields[key] = value
	}
	if fields["Service"] != "sshd" || fields["Remote"] != "yes" || fields["Active"] != "yes" {
		return netip.Addr{}, errSSHSource
	}
	return netip.ParseAddr(fields["RemoteHost"])
}

// sudo commonly drops SSH_* variables. Ask logind about this process's
// session only. Never pick a user from the global login list or guess via DNS.
func logindAddress() (netip.Addr, error) {
	if runtime.GOOS != "linux" {
		return netip.Addr{}, errSSHSource
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/loginctl", "show-session", "self", "--no-pager", "-p", "Service", "-p", "Remote", "-p", "RemoteHost", "-p", "Active")
	cmd.Env = []string{"LC_ALL=C"}
	out, err := cmd.Output()
	if err != nil {
		return netip.Addr{}, errSSHSource
	}
	return sessionAddress(string(out))
}

func detectSSH(connection, client string, fallback func() (netip.Addr, error)) (string, error) {
	var addr netip.Addr
	var err error
	switch {
	case connection != "":
		var src, dst uint16
		addr, src, dst, err = parseSSH(connection, true)
		if client != "" {
			ip, a, b, e := parseSSH(client, false)
			if e != nil || addr != ip || src != a || dst != b {
				return "", errSSHSource
			}
		}
	case client != "":
		addr, _, _, err = parseSSH(client, false)
	default:
		addr, err = fallback()
	}
	if err != nil || !addr.IsValid() || addr.Zone() != "" || !standalone.PublicIP(addr) {
		return "", errSSHSource
	}
	return addr.Unmap().String(), nil
}

func currentSSHIP() (string, error) {
	return detectSSH(os.Getenv("SSH_CONNECTION"), os.Getenv("SSH_CLIENT"), logindAddress)
}
