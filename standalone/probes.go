package standalone

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/publicsuffix"
	"golang.org/x/sync/singleflight"
)

// Server-side checks are separate from the visitor's redirect logic. Only
// public web addresses may be dialled, and the validated IP is pinned for
// the connection. Never forward cookies or follow a redirect.
var restrictedNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("168.63.129.16/32"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
}
var errNotPublic = errors.New("非公网 Web 地址")

func routable(ip netip.Addr, settings Settings) bool {
	ip = ip.Unmap()
	return PublicIP(ip) && ip.String() != settings.IPv4 && ip.String() != settings.IPv6
}

// PublicIP excludes local, shared, documentation and reserved ranges for
// automatic SSH grants and outbound monitoring. Manual grants may be private.
func PublicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.Zone() != "" || !publicMailIP(ip) {
		return false
	}
	if ip.Is6() && ip.As16()[0]&0xe0 != 0x20 {
		return false
	}
	for _, block := range restrictedNetworks {
		if block.Contains(ip) {
			return false
		}
	}
	return true
}

type probeClient struct {
	lookup func(context.Context, string, string) ([]netip.Addr, error)
	http   *http.Client
}

func newProbeClient(settings Settings) *probeClient {
	p := &probeClient{lookup: net.DefaultResolver.LookupNetIP}
	tr := &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 32 << 10}
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil || port != "443" && port != "80" {
			return nil, errNotPublic
		}
		ips, err := p.lookup(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		for _, ip := range ips {
			if !routable(ip, settings) {
				return nil, errNotPublic
			}
		}
		var dial net.Dialer
		for _, ip := range ips {
			conn, e := dial.DialContext(ctx, "tcp", net.JoinHostPort(ip.Unmap().String(), port))
			if e == nil {
				return conn, nil
			}
			err = e
		}
		if err == nil {
			err = errNotPublic
		}
		return nil, err
	}
	p.http = &http.Client{Transport: tr, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return p
}

func (p *probeClient) dns(ctx context.Context, domain string, settings Settings) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ips, err := p.lookup(ctx, "ip", domain+".")
	if err != nil || len(ips) == 0 {
		return "未解析到地址"
	}
	expected := map[string]bool{}
	if settings.IPv4 != "" {
		expected[settings.IPv4] = true
	}
	if settings.IPv6 != "" {
		expected[settings.IPv6] = true
	}
	for _, ip := range ips {
		key := ip.Unmap().String()
		if _, ok := expected[key]; !ok {
			return "解析与服务器 IP 不符"
		}
		expected[key] = false
	}
	for _, missing := range expected {
		if missing {
			return "缺少已配置的服务器地址"
		}
	}
	return ""
}

func (p *probeClient) target(ctx context.Context, raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.Port() != "" && u.Port() != "80" && u.Port() != "443" {
		return "跳过"
	}
	// Do not transmit query tokens or fragments to a background probe.
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u.String(), nil)
	if err != nil {
		return "跳过"
	}
	req.Header.Set("User-Agent", "Leap-Health/1")
	res, err := p.http.Do(req)
	if errors.Is(err, errNotPublic) {
		return "跳过"
	}
	if err != nil {
		return "连接失败"
	}
	defer res.Body.Close()
	if res.StatusCode == 405 || res.StatusCode == 501 {
		return "不支持 HEAD"
	}
	if res.StatusCode >= 200 && res.StatusCode < 400 {
		return "可达"
	}
	return fmt.Sprintf("HTTP %d", res.StatusCode)
}

// IANA publishes the registry mapping used for RDAP. Query only the
// registrable domain, never the private admin subdomain or provider tokens.
type registryCache struct {
	mu       sync.Mutex
	services map[string]string
	until    time.Time
	dates    map[string]registration
	group    singleflight.Group
}
type registration struct {
	Expires time.Time
	Until   time.Time
}

func (p *probeClient) readJSON(ctx context.Context, endpoint string, out any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil || req.URL.Scheme != "https" || req.URL.User != nil {
		return errNotPublic
	}
	req.Header.Set("Accept", "application/rdap+json, application/json")
	resp, err := p.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return errors.New("无法读取注册信息")
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}
func (c *registryCache) service(ctx context.Context, p *probeClient, domain string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if now.After(c.until) {
		var bootstrap struct{ Services [][2][]string }
		c.until = now.Add(time.Hour)
		if p.readJSON(ctx, "https://data.iana.org/rdap/dns.json", &bootstrap) == nil {
			c.services = map[string]string{}
			for _, entry := range bootstrap.Services {
				for _, base := range entry[1] {
					if strings.HasPrefix(base, "https://") {
						for _, suffix := range entry[0] {
							c.services[suffix] = strings.TrimRight(base, "/")
						}
						break
					}
				}
			}
			c.until = now.Add(24 * time.Hour)
		}
	}
	for suffix := domain; suffix != ""; {
		if base := c.services[suffix]; base != "" {
			return base
		}
		_, suffix, _ = strings.Cut(suffix, ".")
	}
	return ""
}

func (c *registryCache) expiry(ctx context.Context, p *probeClient, domain string) (string, time.Time) {
	root, err := publicsuffix.EffectiveTLDPlusOne(domain)
	if err != nil {
		return domain, time.Time{}
	}
	value, _, _ := c.group.Do(root, func() (any, error) {
		now := time.Now()
		c.mu.Lock()
		item := c.dates[root]
		c.mu.Unlock()
		if now.Before(item.Until) {
			return item.Expires, nil
		}
		var data struct {
			LDHName string
			Events  []struct{ EventAction, EventDate string }
		}
		item = registration{Until: now.Add(6 * time.Hour)}
		if base := c.service(ctx, p, root); base != "" && p.readJSON(ctx, base+"/domain/"+url.PathEscape(root), &data) == nil && strings.EqualFold(strings.TrimSuffix(data.LDHName, "."), root) {
			for _, e := range data.Events {
				if e.EventAction == "expiration" {
					if expires, err := time.Parse(time.RFC3339, e.EventDate); err == nil {
						item = registration{expires, now.Add(24 * time.Hour)}
						break
					}
				}
			}
		}
		c.mu.Lock()
		if c.dates == nil {
			c.dates = map[string]registration{}
		}
		if len(c.dates) > 2000 {
			clear(c.dates)
		}
		c.dates[root] = item
		c.mu.Unlock()
		return item.Expires, nil
	})
	return root, value.(time.Time)
}

func expiryStage(now, expiry time.Time, thresholds ...int) string {
	if expiry.IsZero() {
		return ""
	}
	if !expiry.After(now) {
		return "已到期"
	}
	for _, day := range thresholds {
		if expiry.Sub(now) <= time.Duration(day)*24*time.Hour {
			return fmt.Sprintf("%d 天内到期", day)
		}
	}
	return ""
}

type siteHealth struct {
	Indeterminate bool              `json:"-"`
	Domain        string            `json:"domain"`
	Checked       time.Time         `json:"checked"`
	DNS           string            `json:"dns,omitempty"`
	Certificate   string            `json:"certificate,omitempty"`
	Registration  string            `json:"registration,omitempty"`
	Root          string            `json:"root,omitempty"`
	Targets       []string          `json:"targets,omitempty"`
	Problems      map[string]string `json:"problems,omitempty"`
}

func checkSite(ctx context.Context, p *probeClient, c *registryCache, v Site, settings Settings, cert certificate, o monitorOptions, now time.Time) siteHealth {
	out := siteHealth{Domain: v.Domain, Checked: now, Problems: map[string]string{}}
	if o.DNS {
		out.DNS = p.dns(ctx, v.Domain, settings)
		if out.DNS == "" {
			out.DNS = "与服务器 IP 一致"
		} else {
			out.Problems["dns"] = out.DNS
		}
	}
	if o.Certificate {
		out.Certificate = "等待首次 HTTPS 访问"
		if !cert.Expires.IsZero() {
			out.Certificate = cert.Expires.In(backupZone).Format("2006-01-02 15:04") + " 到期"
			if stage := expiryStage(now, cert.Expires, 1, 3, 7); stage != "" {
				out.Problems["certificate"] = stage + " · " + out.Certificate
			}
		}
	}
	if o.Expiry {
		root, date := c.expiry(ctx, p, v.Domain)
		out.Root = root
		out.Registration = "未知"
		if !date.IsZero() {
			out.Registration = date.In(backupZone).Format("2006-01-02") + " 到期"
			if stage := expiryStage(now, date, 1, 3, 7, 15, 30); stage != "" {
				out.Problems["expiry"] = stage + " · " + out.Registration
			}
		}
	}
	if o.Targets {
		values := append(slices.Clone(v.destinations()), v.Fallback.URLs...)
		if v.Fallback.Source != "" {
			values = append(values, "https://"+v.Fallback.Source)
		}
		failures, reachable := 0, false
		for i, raw := range values {
			if ctx.Err() != nil {
				out.Targets = append(out.Targets, "本轮未检查完")
				break
			}
			label := fmt.Sprintf("目标 %d", i+1)
			if i >= len(v.destinations()) {
				label = fmt.Sprintf("兜底 %d", i-len(v.destinations())+1)
			}
			status := p.target(ctx, raw)
			if status == "可达" {
				reachable = true
			}
			if status != "可达" && status != "跳过" && status != "不支持 HEAD" {
				failures++
			}
			out.Targets = append(out.Targets, label+" · "+status)
		}
		out.Indeterminate = len(values) > 0 && !reachable && failures < len(values)
		if failures > 0 && failures == len(values) {
			out.Problems["targets"] = "全部跳转目标和兜底地址均不可用"
		}
	}
	return out
}
