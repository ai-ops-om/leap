// Package gateway integrates domain routing with Caddy.
package gateway

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/caddyserver/caddy/v2/caddyconfig/httpcaddyfile"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

func init() {
	caddy.RegisterModule(new(App))
	httpcaddyfile.RegisterGlobalOption("gateway", parseApp)
}

// App owns the business Redis client shared by HTTP and TLS modules.
// Caddy configurations own separate instances so reloads do not replace globals.
type App struct {
	Local            bool `json:"local,omitempty"`
	local            atomic.Pointer[localRoutes]
	Address          string          `json:"address,omitempty"`
	Username         string          `json:"username,omitempty"`
	Password         string          `json:"password,omitempty"`
	DB               int             `json:"db,omitempty"`
	PoolSize         int             `json:"pool_size,omitempty"`
	MinIdleConns     int             `json:"min_idle_conns,omitempty"`
	Timeout          caddy.Duration  `json:"timeout,omitempty"`
	TLSEnabled       bool            `json:"tls_enabled,omitempty"`
	DomainMap        string          `json:"domain_map,omitempty"`
	CacheTTL         caddy.Duration  `json:"cache_ttl,omitempty"`
	NegativeCacheTTL caddy.Duration  `json:"negative_cache_ttl,omitempty"`
	CacheSize        int             `json:"cache_size,omitempty"`
	ProbeParallelism int             `json:"probe_parallelism,omitempty"`
	ProbeTimeout     caddy.Duration  `json:"probe_timeout,omitempty"`
	ProbeBudget      caddy.Duration  `json:"probe_budget,omitempty"`
	RedirectDelay    *caddy.Duration `json:"redirect_delay,omitempty"`
	ProbeMode        string          `json:"probe_mode,omitempty"`
	ProbeMethod      string          `json:"probe_method,omitempty"`
	RedirectHTML     string          `json:"redirect_html,omitempty"`
	EntrySecret      string          `json:"entry_secret,omitempty"`
	EntryDifficulty  int             `json:"entry_difficulty,omitempty"`
	EntryBatchSize   int             `json:"entry_batch_size,omitempty"`

	client          *redis.Client
	logger          *zap.Logger
	closeOnce       sync.Once
	closeErr        error
	cache           *mappingCache
	pages           *mappingCache
	reports         reportDeduper
	entry           entryAccess
	trackedServers  sync.Map
	connections     TCPGauge
	requests        atomic.Uint64
	cacheHits       atomic.Uint64
	cacheMisses     atomic.Uint64
	redisOps        atomic.Uint64
	redisErrors     atomic.Uint64
	redisMicros     atomic.Uint64
	invalidMappings atomic.Uint64
	reportsRejected atomic.Uint64
	reportsDeduped  atomic.Uint64
}

func (*App) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{ID: "gateway", New: func() caddy.Module { return new(App) }}
}

func (a *App) Provision(ctx caddy.Context) error {
	if err := validateRedirectHTML(a.RedirectHTML); err != nil {
		return err
	}
	replacer := caddy.NewReplacer()
	a.Address = replacer.ReplaceAll(a.Address, "")
	a.Username = replacer.ReplaceAll(a.Username, "")
	a.Password = replacer.ReplaceAll(a.Password, "")
	a.EntrySecret = replacer.ReplaceAll(a.EntrySecret, "")
	if err := a.initEntry(); err != nil {
		return err
	}
	if a.Address == "" {
		a.Address = "127.0.0.1:6379"
	}
	if a.DomainMap == "" {
		a.DomainMap = "domain_map"
	}
	if a.Timeout == 0 {
		a.Timeout = caddy.Duration(time.Second)
	}
	if a.Timeout < 0 || a.DB < 0 || a.PoolSize < 0 || a.MinIdleConns < 0 {
		return fmt.Errorf("gateway: timeout must be positive; DB and pool sizes must be nonnegative")
	}
	a.logger = ctx.Logger()
	if !a.Local {
		if _, _, err := net.SplitHostPort(a.Address); err != nil {
			return fmt.Errorf("gateway Redis address: %w", err)
		}

		timeout := time.Duration(a.Timeout)
		opts := &redis.Options{
			Addr: a.Address, Username: a.Username, Password: a.Password, DB: a.DB,
			PoolSize: a.PoolSize, MinIdleConns: a.MinIdleConns,
			DialTimeout: timeout, ReadTimeout: timeout, WriteTimeout: timeout,
			PoolTimeout: timeout, ContextTimeoutEnabled: true, MaxRetries: -1,
		}
		if a.TLSEnabled {
			opts.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		}
		a.client = redis.NewClient(opts)
	}
	if a.CacheTTL < 0 || a.NegativeCacheTTL < 0 || a.CacheSize < 0 {
		return fmt.Errorf("cache settings must be nonnegative")
	}
	if a.CacheSize == 0 && a.CacheTTL > 0 {
		a.CacheSize = 10000
	}
	if a.CacheSize > 1000000 {
		return fmt.Errorf("cache_size exceeds maximum")
	}
	a.cache = newMappingCache(a.CacheSize, time.Duration(a.CacheTTL), time.Duration(a.NegativeCacheTTL))
	a.pages = newMappingCache(128, 24*time.Hour, 0)
	if a.ProbeParallelism == 0 {
		a.ProbeParallelism = 1
	}
	if a.ProbeTimeout == 0 {
		a.ProbeTimeout = caddy.Duration(5 * time.Second)
	}
	if a.ProbeMode == "" {
		a.ProbeMode = "reachability"
	}
	if a.ProbeMethod == "" {
		a.ProbeMethod = "HEAD"
	}
	if a.ProbeParallelism < 1 || a.ProbeParallelism > 8 || a.ProbeTimeout < 0 || a.ProbeBudget < 0 || a.RedirectDelay != nil && *a.RedirectDelay < 0 {
		return fmt.Errorf("invalid probe timing or concurrency settings")
	}
	if a.ProbeMode != "reachability" && a.ProbeMode != "http" {
		return fmt.Errorf("probe_mode must be reachability or http")
	}
	if a.ProbeMethod != "HEAD" && a.ProbeMethod != "GET" {
		return fmt.Errorf("probe_method must be HEAD or GET")
	}
	return nil
}

func (a *App) Start() error { return nil }
func (a *App) Stop() error  { return nil }

// Cleanup also runs for proposed configurations discarded before Start.
func (a *App) Cleanup() error {
	a.closeOnce.Do(func() {
		if a.client != nil {
			a.closeErr = a.client.Close()
		}
	})
	return a.closeErr
}

func (a *App) requestContext(parent context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, time.Duration(a.Timeout))
}

func (a *App) allowed(ctx context.Context, domain string) (bool, error) {
	if a.Local || a.cache.enabled() || strings.Contains(domain, ":") {
		_, err := a.rawMapping(ctx, domain)
		if err == redis.Nil {
			return false, nil
		}
		return err == nil, err
	}
	ctx, cancel := a.requestContext(ctx)
	defer cancel()
	// Keep the original byte-for-byte Redis field lookup; never rewrite keys.
	a.redisOps.Add(1)
	start := time.Now()
	exists, err := a.client.HExists(ctx, a.DomainMap, domain).Result()
	a.redisMicros.Add(uint64(time.Since(start).Microseconds()))
	if err != nil {
		a.redisErrors.Add(1)
	}
	return exists, err
}

func parseApp(d *caddyfile.Dispenser, existing any) (any, error) {
	if existing != nil {
		return nil, d.Err("gateway may only be configured once")
	}
	var a App
	d.Next()
	if d.NextArg() {
		return nil, d.ArgErr()
	}
	for d.NextBlock(0) {
		key := d.Val()
		var value string
		if !d.AllArgs(&value) {
			return nil, d.ArgErr()
		}
		var err error
		switch key {
		case "local":
			a.Local, err = strconv.ParseBool(value)
		case "address":
			a.Address = value
		case "username":
			a.Username = value
		case "password":
			a.Password = value
		case "db":
			a.DB, err = strconv.Atoi(value)
		case "pool_size":
			a.PoolSize, err = strconv.Atoi(value)
		case "min_idle_conns":
			a.MinIdleConns, err = strconv.Atoi(value)
		case "timeout":
			var duration time.Duration
			duration, err = caddy.ParseDuration(value)
			a.Timeout = caddy.Duration(duration)
		case "tls_enabled":
			a.TLSEnabled, err = strconv.ParseBool(value)
		case "domain_map":
			a.DomainMap = value
		case "cache_size":
			a.CacheSize, err = strconv.Atoi(value)
		case "probe_parallelism":
			a.ProbeParallelism, err = strconv.Atoi(value)
		case "probe_mode":
			a.ProbeMode = value
		case "probe_method":
			a.ProbeMethod = value
		case "entry_secret":
			a.EntrySecret = value
		case "entry_difficulty":
			a.EntryDifficulty, err = strconv.Atoi(value)
		case "entry_batch_size":
			a.EntryBatchSize, err = strconv.Atoi(value)
		case "redirect_page_base64":
			var decoded []byte
			decoded, err = base64.StdEncoding.DecodeString(value)
			a.RedirectHTML = string(decoded)
		case "probe_timeout", "probe_budget", "redirect_delay":
			var duration time.Duration
			duration, err = caddy.ParseDuration(value)
			d := caddy.Duration(duration)
			switch key {
			case "probe_timeout":
				a.ProbeTimeout = d
			case "probe_budget":
				a.ProbeBudget = d
			case "redirect_delay":
				a.RedirectDelay = &d
			}
		case "cache_ttl", "negative_cache_ttl":
			var duration time.Duration
			duration, err = caddy.ParseDuration(value)
			if key == "cache_ttl" {
				a.CacheTTL = caddy.Duration(duration)
			} else {
				a.NegativeCacheTTL = caddy.Duration(duration)
			}
		default:
			return nil, d.Errf("unknown gateway option %q", key)
		}
		if err != nil {
			return nil, d.Errf("invalid %s: %v", key, err)
		}
	}
	return httpcaddyfile.App{Name: "gateway", Value: caddyconfig.JSON(&a, nil)}, nil
}

var (
	_ caddy.App          = (*App)(nil)
	_ caddy.Provisioner  = (*App)(nil)
	_ caddy.CleanerUpper = (*App)(nil)
)
