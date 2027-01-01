package standalone

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/ai-ops-om/leap/gateway"
	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig"
	_ "github.com/caddyserver/caddy/v2/modules/standard"
	_ "github.com/mholt/caddy-ratelimit"
)

//go:embed routes.caddyfile
var gatewayRoutes string

type Options struct {
	proxyKey, logKey                         string
	Version                                  string
	DataDir, AdminListen, AdminDomain, Email string
	HTTPPort, HTTPSPort                      int
	HTTPOnly                                 bool
}

func (o Options) validate() error {
	host, port, err := net.SplitHostPort(o.AdminListen)
	_ = host
	if err != nil {
		return errors.New("管理地址请使用 IP:端口")
	}
	n, e := strconv.Atoi(port)
	if e != nil || n < 1 || n > 65535 {
		return errors.New("管理端口无效")
	}
	if o.HTTPPort < 1 || o.HTTPPort > 65535 || o.HTTPSPort < 1 || o.HTTPSPort > 65535 || o.HTTPPort == o.HTTPSPort || n == o.HTTPPort || n == o.HTTPSPort {
		return errors.New("管理、HTTP 和 HTTPS 端口必须有效且互不相同")
	}
	if o.AdminDomain != "" {
		if _, err := normalizeDomain(o.AdminDomain); err != nil {
			return err
		}
	}
	return nil
}

// Only validated ports and hostnames enter the adapter. Site URLs and DNS
// credentials are never interpolated into a Caddyfile or its persisted config.
func runtimeConfig(o Options, value state) ([]byte, error) {
	if err := o.validate(); err != nil {
		return nil, err
	}
	var config strings.Builder
	fmt.Fprintf(&config, `{
 admin off
 persist_config off
 grace_period 10s
 metrics
 http_port %d
 https_port %d
 gateway {
  local true
  timeout 1s
  cache_ttl 3s
  negative_cache_ttl 1s
  cache_size 10000
  probe_parallelism 1
  probe_timeout 5s
  probe_budget 0s
  redirect_delay 1s
  probe_mode reachability
 }
 servers {
  timeouts {
   idle 60s
  }
 }
`, o.HTTPPort, o.HTTPSPort)
	if !o.HTTPOnly {
		config.WriteString(" on_demand_tls {\n  permission gateway\n }\n")
		if o.Email != "" {
			if !regexp.MustCompile(`^[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+$`).MatchString(o.Email) {
				return nil, errors.New("证书通知邮箱格式无效")
			}
			fmt.Fprintf(&config, " email %s\n", o.Email)
		}
	}
	config.WriteString("}\n" + gatewayRoutes + "\n")
	fmt.Fprintf(&config, ":%d {\n import gateway_routes\n}\n", o.HTTPPort)
	if !o.HTTPOnly {
		fmt.Fprintf(&config, ":%d {\n tls {\n  on_demand\n }\n import gateway_routes\n}\n", o.HTTPSPort)
	}
	admin := o.adminConfig(value)
	if admin.Domain != "" {
		domain, err := normalizeDomain(admin.Domain)
		if err != nil {
			return nil, err
		}
		_, port, _ := net.SplitHostPort(o.AdminListen)
		scheme, listen := "https", o.HTTPSPort
		if o.HTTPOnly {
			scheme, listen = "http", o.HTTPPort
		}
		allowed := strings.Fields(admin.AllowedIPs)
		if len(allowed) == 0 && (admin.Stealth || admin.AllowedIPs != "") {
			return nil, errors.New("后台访问 IP 无效")
		}
		for _, ip := range allowed {
			if net.ParseIP(ip) == nil {
				return nil, errors.New("后台访问 IP 无效")
			}
		}
		var deny string
		key := o.logKey
		if key == "" {
			key = "unbound"
		}
		if admin.Stealth {
			deny = fmt.Sprintf("  @blocked not leap_remote_ip %s\n  leap_drop @blocked %s\n", key, key)
			// A host-specific HTTP route takes precedence over Caddy's generated
			// redirects. Active ACME challenges run before user HTTP handlers.
			if !o.HTTPOnly {
				dest := domain
				if o.HTTPSPort != 443 {
					dest = net.JoinHostPort(domain, strconv.Itoa(o.HTTPSPort))
				}
				fmt.Fprintf(&config, "http://%s:%d {\n log_skip\n route {\n%s  redir https://%s{uri} 308\n }\n}\n", domain, o.HTTPPort, deny, dest)
			}
		}
		fmt.Fprintf(&config, "%s://%s:%d {\n log_skip\n route {\n%s", scheme, domain, listen, deny)
		matcher := ""
		if !admin.Stealth && len(allowed) > 0 {
			fmt.Fprintf(&config, "  @allowed leap_remote_ip %s\n", key)
			matcher = "@allowed "
		}
		fmt.Fprintf(&config, "  reverse_proxy %s127.0.0.1:%s", matcher, port)
		if o.proxyKey != "" {
			fmt.Fprintf(&config, " {\n   header_up X-Leap-Proxy %s\n  }", o.proxyKey)
		}
		config.WriteString("\n")
		if matcher != "" {
			config.WriteString("  header Referrer-Policy no-referrer\n  header Cache-Control no-store\n  redir http://127.0.0.1/ 303\n")
		}
		config.WriteString(" }\n")
		config.WriteString("}\n")
	}
	raw, _, err := caddyconfig.GetAdapter("caddyfile").Adapt([]byte(config.String()), nil)
	if err != nil {
		return nil, err
	}
	var cfg map[string]json.RawMessage
	if err = json.Unmarshal(raw, &cfg); err != nil {
		return nil, err
	}
	storage := value.certificateDir()
	cfg["storage"], err = json.Marshal(map[string]string{"module": "file_system", "root": filepath.Join(o.DataDir, storage)})
	if err != nil {
		return nil, err
	}
	return json.Marshal(cfg)
}

func localSites(value state) map[string]gateway.LocalSite {
	sites := make(map[string]gateway.LocalSite, len(value.Sites))
	for _, site := range value.Sites {
		if !site.Enabled || site.DNSStatus != "ready" {
			continue
		}
		sites[site.Domain] = gateway.LocalSite{Targets: site.destinations(), FallbackURLs: site.Fallback.URLs, FallbackSource: site.Fallback.Source}
	}
	return sites
}

// Normal edits swap an immutable snapshot. Listeners, proof replay checks,
// rate limits and in-flight browser sessions remain alive across site changes.
func (s *Server) applyGateway(value state) error {
	storage := value.certificateDir()
	admin := s.options.adminConfig(value)
	// Individual IP addresses are read from the current policy, not the Caddyfile.
	route := adminHTTPS{Domain: admin.Domain, Stealth: admin.Stealth}
	if admin.AllowedIPs != "" {
		route.AllowedIPs = "restricted"
	}
	if s.gatewayApp == nil || s.activeStorage != storage || route != s.activeAdmin {
		raw, err := runtimeConfig(s.options, value)
		if err != nil {
			return err
		}
		raw, err = s.logs.attach(raw)
		if err != nil {
			return err
		}
		if err = caddy.Load(raw, false); err != nil {
			return err
		}
		module, err := caddy.ActiveContext().App("gateway")
		if err != nil {
			return err
		}
		s.gatewayApp = module.(*gateway.App)
		m := s.logs.monitor
		m.mu.Lock()
		m.gatewayConnections = s.gatewayApp.TCPConnections
		m.mu.Unlock()
		s.activeStorage = storage
		s.activeAdmin = route
	}
	return s.gatewayApp.ReplaceLocalSites(localSites(value), admin.Domain, s.observe)
}

// Switch Caddy storage together with the persisted state. Until the database
// commit the old certificate tree is untouched, even across a process crash.
func (v state) certificateDir() string {
	if v.Password == "" {
		return "bootstrap-certificates"
	}
	if v.CertificateGeneration == 0 {
		return "certificates"
	}
	return "certificates-" + strconv.FormatInt(v.CertificateGeneration, 10)
}
