package standalone

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/httpcaddyfile"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
)

// Use the same connection termination as Caddy's abort handler. Count only
// aggregate rejections, without retaining the attempted path or credentials.
type adminDrop struct {
	Instance string `json:"instance"`
}

func init() {
	caddy.RegisterModule(adminDrop{})
	httpcaddyfile.RegisterHandlerDirective("leap_drop", func(h httpcaddyfile.Helper) (caddyhttp.MiddlewareHandler, error) {
		var d adminDrop
		h.Next()
		if !h.AllArgs(&d.Instance) {
			return nil, h.ArgErr()
		}
		return d, nil
	})
}
func (adminDrop) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{ID: "http.handlers.leap_drop", New: func() caddy.Module { return new(adminDrop) }}
}
func (d adminDrop) ServeHTTP(_ http.ResponseWriter, _ *http.Request, _ caddyhttp.Handler) error {
	if dest, ok := logDestinations.Load(d.Instance); ok {
		dest.(*localLogs).denied.Add(1)
	}
	panic(http.ErrAbortHandler)
}

func loopbackPeer(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	peer, err := netip.ParseAddr(host)
	return err == nil && peer.Unmap().IsLoopback()
}

// Public callers cannot opt into the trusted proxy path with a Host header
// or forwarded headers. The reverse proxy overwrites the per-process marker.
func (s *Server) throughHTTPS(r *http.Request) bool {
	domain := s.adminDomain()
	return !s.options.HTTPOnly && domain != "" && strings.EqualFold(strings.Split(r.Host, ":")[0], domain) &&
		loopbackPeer(r) && r.Header.Get("X-Forwarded-Proto") == "https" &&
		s.options.proxyKey != "" && r.Header.Get("X-Leap-Proxy") == s.options.proxyKey
}

func (s *Server) setProtection(w http.ResponseWriter, r *http.Request, current session) {
	var in struct {
		credentials
		Domain      string  `json:"domain"`
		Stealth     bool    `json:"stealth"`
		LocalOnly   bool    `json:"local_only"`
		AllowedIPs  string  `json:"allowed_ips"`
		PreviousIPs *string `json:"previous_ips"`
	}
	if err := decode(w, r, &in); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	value := s.store.state
	cfg := s.options.adminConfig(value)
	if in.Domain != cfg.Domain || cfg.Domain == "" || s.options.HTTPOnly {
		writeError(w, 409, "请先配置后台 HTTPS 域名并刷新页面")
		return
	}
	if in.PreviousIPs != nil && *in.PreviousIPs != cfg.AllowedIPs {
		writeError(w, 409, "IP 白名单已变化，请刷新页面")
		return
	}
	if s.options.AdminDomain != "" {
		if in.Stealth {
			ips, err := adminIPs(in.AllowedIPs, s.clientIP(r), false)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			cfg.AllowedIPs = ips
		}
	}
	if in.Stealth && (cfg.AllowedIPs == "" || !slices.Contains(strings.Fields(cfg.AllowedIPs), s.clientIP(r))) {
		writeError(w, 409, "请先开启后台 IP 限制，并将当前登录 IP 加入白名单")
		return
	}
	if in.LocalOnly && (current.HTTPSDomain != cfg.Domain || !s.throughHTTPS(r)) {
		writeError(w, 403, "请从后台 HTTPS 域名重新登录后再关闭公网管理端口")
		return
	}
	changed := in.LocalOnly != cfg.LocalOnly
	if changed && (s.listener == nil || onlyLoopback(s.options.AdminListen)) {
		writeError(w, 409, "监听地址由启动参数或外部服务管理")
		return
	}
	if !s.reauth(w, r, in.credentials) {
		return
	}
	cfg.LocalOnly = in.LocalOnly
	cfg.Stealth = in.Stealth
	next := value
	next.AdminHTTPS = cfg
	if changed {
		if err := s.listener.switchBind(in.LocalOnly); err != nil {
			writeError(w, 500, "切换管理端口失败，请检查端口占用和服务日志")
			return
		}
	}
	if err := s.commit(next); err != nil {
		if changed {
			if e := s.listener.switchBind(!in.LocalOnly); e != nil {
				writeError(w, 500, "管理端口恢复失败，请在服务器上重启 leap")
				return
			}
		}
		writeError(w, 500, err.Error())
		return
	}
	for id, v := range s.sessions {
		if v.ID != current.ID && cfg.LocalOnly && v.HTTPSDomain != cfg.Domain {
			delete(s.sessions, id)
		}
	}
	auditObject(w, cfg.Domain+" · "+switchLabel("隐身", cfg.Stealth)+" · "+switchLabel("仅本机监听", cfg.LocalOnly), 0)
	writeJSON(w, 200, s.adminInfo(r))
}

func switchLabel(name string, enabled bool) string {
	if enabled {
		return name + "已开启"
	}
	return name + "已关闭"
}

func onlyLoopback(addr string) bool {
	host, _, _ := net.SplitHostPort(addr)
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

// Offline recovery only re-enables the configured listener. The entry path,
// password, OTP, DNS settings and public website routes are unchanged.
func RestoreAdminPort(dir string) error {
	if _, err := os.Stat(filepath.Join(dir, "gateway.db")); err != nil {
		return errors.New("未找到本机数据库，请检查 --data-dir")
	}
	st, err := openStore(dir)
	if err != nil {
		return err
	}
	defer st.db.Close()
	v := st.state
	v.AdminHTTPS.LocalOnly = false
	v.AdminHTTPS.Stealth = false
	if err = st.save(v); err != nil {
		return err
	}
	s := &Server{store: st}
	s.audit(auditEntry{Actor: "本机终端", Action: "恢复管理端口", Result: "成功"})
	return nil
}
