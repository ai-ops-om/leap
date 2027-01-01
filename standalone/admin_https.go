package standalone

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// This address belongs to this installation, even when restoring a backup.
type adminHTTPS struct {
	Stealth    bool   `json:"stealth"`
	LocalOnly  bool   `json:"local_only"`
	Domain     string `json:"domain"`
	AccountID  string `json:"account_id,omitempty"`
	ZoneID     string `json:"zone_id,omitempty"`
	AllowedIPs string `json:"allowed_ips"`
}

func (o Options) adminConfig(v state) adminHTTPS {
	if o.AdminDomain != "" {
		if v.AdminHTTPS.Domain == o.AdminDomain {
			return v.AdminHTTPS
		}
		return adminHTTPS{Domain: o.AdminDomain, LocalOnly: v.AdminHTTPS.LocalOnly}
	}
	if o.HTTPOnly {
		return adminHTTPS{}
	}
	return v.AdminHTTPS
}

func (s *Server) adminDomain() string {
	return s.options.adminConfig(s.store.state).Domain
}

func (s *Server) adminInfo(r *http.Request) map[string]any {
	cfg := s.options.adminConfig(s.store.state)
	url := ""
	if cfg.Domain != "" && !s.options.HTTPOnly {
		url = "https://" + cfg.Domain
		if s.options.HTTPSPort != 443 {
			url += ":" + strconv.Itoa(s.options.HTTPSPort)
		}
	}
	current, ok := s.current(r)
	_, port, _ := net.SplitHostPort(s.options.AdminListen)
	return map[string]any{"config": cfg, "temporary": s.store.state.AdminGrants, "https_login": ok && s.throughHTTPS(r) && current.HTTPSDomain == cfg.Domain, "port": port, "fixed_local": onlyLoopback(s.options.AdminListen), "denied": s.logs.denied.Load(), "url": url, "client_ip": s.clientIP(r), "managed_by_cli": s.options.AdminDomain != ""}
}

func adminIPs(raw, current string, public bool) (string, error) {
	if public {
		return "", nil
	}
	var ips []string
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return strings.ContainsRune(",， \n\t\r", r) }) {
		ip, err := canonicalAdminIP(part)
		if err != nil {
			return "", errors.New("请填写有效的 IP 地址，多个地址用逗号分隔")
		}
		ips = append(ips, ip)
	}
	if len(ips) > 32 || !slices.Contains(ips, current) {
		return "", errors.New("请保留当前登录 IP，最多可填写 32 个地址")
	}
	slices.Sort(ips)
	return strings.Join(slices.Compact(ips), " "), nil
}

type adminInput struct {
	credentials
	AccountID   string  `json:"account_id"`
	ZoneID      string  `json:"zone_id"`
	Prefix      string  `json:"prefix"`
	Domain      string  `json:"domain"` // confirm the preview, never use it as the source of the zone
	AllowedIPs  string  `json:"allowed_ips"`
	Public      bool    `json:"public"`
	Previous    string  `json:"previous"`
	PreviousIPs *string `json:"previous_ips"`
}

func (s *Server) setAdminHTTPS(w http.ResponseWriter, r *http.Request) {
	if s.options.AdminDomain != "" || s.options.HTTPOnly {
		writeError(w, 409, "启动参数已指定后台域名或关闭了 HTTPS，无法在此修改")
		return
	}
	var in adminInput
	if err := decode(w, r, &in); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	next := copyState(s.store.state)
	if in.Previous != next.AdminHTTPS.Domain || (in.PreviousIPs != nil && *in.PreviousIPs != next.AdminHTTPS.AllowedIPs) {
		writeError(w, 409, "后台域名或 IP 白名单已变更，请刷新后重试")
		return
	}
	if !s.reauth(w, r, in.credentials) {
		return
	}
	if r.Method == http.MethodDelete {
		if next.AdminHTTPS.LocalOnly {
			writeError(w, 409, "请先恢复 IP 管理端口并确认可以登录，再停用后台域名")
			return
		}
		auditObject(w, next.AdminHTTPS.Domain, 0)
		next.AdminHTTPS = adminHTTPS{}
	} else {
		allowed, err := adminIPs(in.AllowedIPs, s.clientIP(r), in.Public)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		if next.AdminHTTPS.LocalOnly && in.Domain != next.AdminHTTPS.Domain {
			writeError(w, 409, "更换域名前，请先恢复 IP 管理端口并确认可以登录")
			return
		}
		if next.AdminHTTPS.Stealth && allowed == "" {
			writeError(w, 409, "请先停用隐身模式，再取消 IP 限制")
			return
		}
		settings, err := validateSettings(next.Settings)
		if err != nil {
			writeError(w, 400, "请先在基本设置中确认服务器公网 IP")
			return
		}
		a, err := s.account(in.AccountID)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		defer cancel()
		provider := s.dns(a)
		zones, err := provider.Zones(ctx)
		if err != nil {
			writeError(w, 502, err.Error())
			return
		}
		i := slices.IndexFunc(zones, func(z Zone) bool { return z.ID == in.ZoneID })
		if i < 0 {
			writeError(w, 400, "请选择该账号托管的主域名")
			return
		}
		prefix := strings.ToLower(strings.TrimSpace(in.Prefix))
		domain, err := normalizeDomain(prefix + "." + zones[i].Name)
		if err != nil || prefix == "" || strings.Contains(prefix, ".") || !strings.HasPrefix(domain, prefix+".") || domain != in.Domain {
			writeError(w, 400, "请核对主域名，只填写一段子域名前缀，例如 admin")
			return
		}
		zone, err := hostedZone(zones, in.ZoneID, domain)
		if err != nil || zone.Name == domain {
			writeError(w, 400, "请使用所选主域名下的一个子域名")
			return
		}
		if slices.ContainsFunc(next.Sites, func(v Site) bool { return v.Domain == domain }) {
			writeError(w, 409, "该域名已用于跳转站点，请换一个子域名前缀")
			return
		}
		auditObject(w, domain, 0)
		if err = ensureAdminDNS(ctx, provider, Site{Domain: domain, Zone: zone}, settings); err != nil {
			writeError(w, 502, err.Error())
			return
		}
		next.AdminHTTPS = adminHTTPS{LocalOnly: next.AdminHTTPS.LocalOnly, Stealth: next.AdminHTTPS.Stealth, Domain: domain, AccountID: a.ID, ZoneID: zone.ID, AllowedIPs: allowed}
	}
	if next.AdminHTTPS.Domain == s.store.state.AdminHTTPS.Domain {
		for _, ip := range strings.Fields(next.AdminHTTPS.AllowedIPs) {
			delete(next.AdminGrants, ip)
		}
	}
	if err := s.commit(next); err != nil {
		writeError(w, 500, err.Error()+"。已创建的 DNS 记录会保留")
		return
	}
	writeJSON(w, 200, s.adminInfo(r))
}

// Only create missing records. Never repoint an unrelated service or turn off a DNS proxy.
func ensureAdminDNS(ctx context.Context, p DNS, site Site, settings Settings) error {
	records, err := p.Records(ctx, site.Zone)
	if err != nil {
		return err
	}
	plan, err := planRecords(site, settings, records)
	if err != nil {
		return err
	}
	for _, r := range plan {
		if r.ID != "" {
			return errors.New("该子域名已有不同的解析或开启了代理，请换个前缀，或在解析商处确认后改为仅 DNS 并指向本机")
		}
	}
	if len(plan) == 0 {
		return nil
	}
	for _, r := range plan {
		if _, err = p.Put(ctx, site.Zone, r); err != nil {
			return fmt.Errorf("解析未全部完成，重试时会核对已有记录。%w", err)
		}
	}
	records, err = p.Records(ctx, site.Zone)
	if err != nil {
		return err
	}
	remaining, err := planRecords(site, settings, records)
	if err != nil {
		return err
	}
	if len(remaining) > 0 {
		return errors.New("服务商尚未确认解析，请稍后重试")
	}
	return nil
}

// Check the actual certificate for this SNI on the local listener, never issue
// an outbound request to an address returned by user-controlled DNS.
func checkAdminHTTPS(ctx context.Context, domain string, port int, settings Settings) (time.Time, error) {
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", domain)
	if err != nil || len(ips) == 0 {
		return time.Time{}, errors.New("正在等待域名解析生效，请稍后再检查")
	}
	for _, ip := range ips {
		addr := ip.Unmap().String()
		if addr != settings.IPv4 && addr != settings.IPv6 {
			return time.Time{}, errors.New("域名尚未指向本机，请核对解析和服务器 IP")
		}
	}
	d := tls.Dialer{Config: &tls.Config{ServerName: domain, MinVersion: tls.VersionTLS12}}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return time.Time{}, errors.New("解析已生效，证书尚未通过验证。请稍后重试，或检查 80、443 端口和服务日志")
	}
	defer conn.Close()
	return conn.(*tls.Conn).ConnectionState().PeerCertificates[0].NotAfter, nil
}
