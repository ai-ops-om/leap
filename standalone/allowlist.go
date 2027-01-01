package standalone

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
)

// A single immutable policy is shared by HTTP, HTTPS and the direct listener.
// Never use a client-supplied forwarded header at the Caddy edge.
type adminRules struct {
	permanent map[string]bool
	temporary map[string]int64
}

func (p *adminRules) allows(ip string, now time.Time) bool {
	return p != nil && (p.permanent[ip] || p.temporary[ip] > now.UnixMilli())
}

type adminIPMatcher struct {
	Instance string `json:"instance"`
}

func init() { caddy.RegisterModule(adminIPMatcher{}) }
func (adminIPMatcher) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{ID: "http.matchers.leap_remote_ip", New: func() caddy.Module { return new(adminIPMatcher) }}
}
func (m *adminIPMatcher) UnmarshalCaddyfile(d *caddyfile.Dispenser) error {
	if !d.Next() || !d.AllArgs(&m.Instance) {
		return d.ArgErr()
	}
	return nil
}
func (m adminIPMatcher) Match(r *http.Request) bool {
	sink, ok := logDestinations.Load(m.Instance)
	if !ok {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && sink.(*localLogs).rules.Load().allows(ip.Unmap().String(), time.Now())
}

var _ caddyhttp.RequestMatcher = adminIPMatcher{}

func (s *Server) publishRules() {
	v := s.store.state
	cfg := s.options.adminConfig(v)
	p := &adminRules{permanent: make(map[string]bool)}
	for _, ip := range strings.Fields(cfg.AllowedIPs) {
		p.permanent[ip] = true
	}
	if cfg.Domain == v.AdminHTTPS.Domain && cfg.AllowedIPs != "" {
		p.temporary = maps.Clone(v.AdminGrants)
	}
	s.logs.rules.Store(p)
	now := time.Now()
	for id, session := range s.sessions {
		if cfg.AllowedIPs != "" && (cfg.Stealth || session.HTTPSDomain == cfg.Domain) && !p.allows(session.IP, now) {
			delete(s.sessions, id)
		}
	}
}

func canonicalAdminIP(raw string) (string, error) {
	ip, err := netip.ParseAddr(strings.TrimSpace(raw))
	ip = ip.Unmap()
	if err != nil || ip.Zone() != "" || ip.IsUnspecified() || ip.IsMulticast() || ip.String() == "255.255.255.255" {
		return "", errors.New("请填写单个 IPv4 或 IPv6 地址，不要附带端口或网段")
	}
	return ip.String(), nil
}

// Called with configMu and mu held. Never touch the public listener, DNS,
// entry path or other whitelist entries while recovering access.
func (s *Server) changeIP(action, raw string, ttl time.Duration, now time.Time) (string, error) {
	ip, err := canonicalAdminIP(raw)
	if err != nil {
		return "", err
	}
	next := s.store.state
	cfg := s.options.adminConfig(next)
	if cfg.Domain == "" || s.options.HTTPOnly {
		return "", errors.New("请先在后台访问中设置 HTTPS 域名")
	}
	if next.Password == "" {
		return "", errors.New("请先完成管理员初始化")
	}
	if ttl < 0 || ttl > 30*24*time.Hour || ttl > 0 && ttl < time.Second {
		return "", errors.New("临时授权时长须在 1 秒至 30 天之间")
	}
	ips := strings.Fields(cfg.AllowedIPs)
	grants := make(map[string]int64)
	if cfg.Domain == next.AdminHTTPS.Domain && len(ips) > 0 {
		for addr, end := range next.AdminGrants {
			if end > now.UnixMilli() {
				grants[addr] = end
			}
		}
	}
	msg := ""
	switch action {
	case "allow-ip":
		if slices.Contains(ips, ip) {
			return ip + " 已在永久白名单中", nil
		}
		if ttl > 0 {
			if len(ips) == 0 {
				return "", errors.New("请先设置至少一个永久 IP，再临时放行")
			}
			until := now.Add(ttl).UnixMilli()
			if until <= grants[ip] {
				return ip + " 已有更长的临时授权", nil
			}
			grants[ip] = until
			if len(grants) > 32 {
				return "", errors.New("临时白名单最多 32 个地址")
			}
			msg = ip + " 临时放行至 " + time.UnixMilli(until).In(backupZone).Format("2006-01-02 15:04:05") + "（北京时间）"
		} else {
			if len(ips) >= 32 {
				return "", errors.New("永久白名单最多 32 个地址，请先清理旧地址")
			}
			delete(grants, ip)
			ips = append(ips, ip)
			slices.Sort(ips)
			msg = "已永久放行 " + ip
		}
	case "remove-ip":
		if i := slices.Index(ips, ip); i >= 0 {
			if len(ips) == 1 {
				return "", errors.New("不能移除最后一个永久 IP，请先添加新地址")
			}
			ips = slices.Delete(ips, i, i+1)
		} else if _, ok := grants[ip]; !ok {
			return "", errors.New("该地址不在有效白名单中")
		}
		delete(grants, ip)
		msg = "已移除 " + ip
	default:
		return "", errors.New("未知的白名单操作")
	}
	cfg.AllowedIPs = strings.Join(ips, " ")
	next.AdminHTTPS = cfg
	next.AdminGrants = grants
	if s.options.adminConfig(s.store.state).AllowedIPs == "" {
		if err = s.commit(next); err != nil {
			return "", err
		}
	} else {
		// An existing whitelist has a live matcher. Avoid even rebuilding site maps.
		if err = s.store.save(next); err != nil {
			return "", errors.New("白名单未保存，请检查磁盘空间")
		}
		s.publishRules()
	}
	return msg + "，立即生效", nil
}

func (s *Server) listIPs(now time.Time) string {
	cfg := s.options.adminConfig(s.store.state)
	if cfg.Domain == "" {
		return "尚未配置后台 HTTPS 域名"
	}
	if cfg.AllowedIPs == "" {
		return "当前后台域名未启用 IP 限制"
	}
	lines := []string{"后台域名 " + cfg.Domain}
	for _, ip := range strings.Fields(cfg.AllowedIPs) {
		lines = append(lines, "永久  "+ip)
	}
	if cfg.Domain == s.store.state.AdminHTTPS.Domain {
		for _, ip := range slices.Sorted(maps.Keys(s.store.state.AdminGrants)) {
			end := s.store.state.AdminGrants[ip]
			if end > now.UnixMilli() {
				lines = append(lines, fmt.Sprintf("临时  %s  至 %s（北京时间）", ip, time.UnixMilli(end).In(backupZone).Format("2006-01-02 15:04:05")))
			}
		}
	}
	return strings.Join(lines, "\n")
}

// Authorization checks the absolute deadline on every request. The worker
// just removes expired state, revokes old sessions and records the expiry.
func (s *Server) expireGrants(now time.Time) {
	s.mu.Lock()
	expired := false
	for _, end := range s.store.state.AdminGrants {
		if end <= now.UnixMilli() {
			expired = true
			break
		}
	}
	s.mu.Unlock()
	if !expired {
		return
	}
	s.configMu.Lock()
	defer s.configMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.store.state
	next.AdminGrants = maps.Clone(next.AdminGrants)
	var removed []string
	for ip, end := range next.AdminGrants {
		if end <= now.UnixMilli() {
			delete(next.AdminGrants, ip)
			removed = append(removed, ip)
		}
	}
	if len(removed) == 0 {
		return
	}
	if err := s.store.save(next); err != nil {
		s.logs.service.add(logEntry{Level: "error", Logger: "access", Message: "临时授权已失效，清理记录失败"})
		return
	}
	s.publishRules()
	for _, ip := range removed {
		s.audit(auditEntry{Actor: "系统", Action: "临时白名单到期", Object: ip, Result: "成功"})
	}
}

// The browser may edit individual addresses only for an existing whitelist.
// Reuse the same validation, storage and live publication as the local CLI.
func (s *Server) adminIPsAPI(w http.ResponseWriter, r *http.Request) {
	cfg := s.options.adminConfig(s.store.state)
	ip := s.clientIP(r)
	now := time.Now()
	if r.Method == http.MethodGet {
		temporary := map[string]int64{}
		if cfg.Domain == s.store.state.AdminHTTPS.Domain && cfg.AllowedIPs != "" {
			for addr, end := range s.store.state.AdminGrants {
				if end > now.UnixMilli() {
					temporary[addr] = end
				}
			}
		}
		writeJSON(w, 200, map[string]any{"permanent": strings.Fields(cfg.AllowedIPs), "temporary": temporary, "current": ip, "domain": cfg.Domain})
		return
	}
	var in struct {
		credentials
		Action  string `json:"action"`
		Domain  string `json:"domain"`
		IP      string `json:"ip"`
		Minutes int    `json:"minutes"`
	}
	if err := decode(w, r, &in); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if in.Domain != cfg.Domain || cfg.AllowedIPs == "" {
		writeError(w, 409, "白名单或域名已变化，请刷新页面")
		return
	}
	addr, err := canonicalAdminIP(in.IP)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if in.Action != "allow-ip" && in.Action != "remove-ip" || in.Minutes < 0 || in.Minutes > 30*24*60 {
		writeError(w, 400, "无效的白名单操作或时长")
		return
	}
	if in.Action == "remove-ip" && addr == ip {
		writeError(w, 409, "无法移除当前登录 IP，请从新地址登录后再操作")
		return
	}
	label := "添加白名单 IP "
	if in.Action == "remove-ip" {
		label = "移除白名单 IP "
	} else if in.Minutes != 0 {
		label = fmt.Sprintf("临时放行 %d 分钟 ", in.Minutes)
	}
	auditObject(w, label+addr, 0)
	if !s.confirmMutation(w, r, in.credentials, label+addr) {
		return
	}
	message, err := s.changeIP(in.Action, addr, time.Duration(in.Minutes)*time.Minute, now)
	if err != nil {
		writeError(w, 409, err.Error())
		return
	}
	writeJSON(w, 200, map[string]string{"message": message})
}
