package gateway

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"
)

type mapping struct {
	host, raw        string
	exists, hasValue bool
	expires          time.Time
}
type mappingCache struct {
	mu                 sync.Mutex
	entries            map[string]*list.Element
	lru                *list.List
	generation         uint64
	size               int
	positive, negative time.Duration
	flights            singleflight.Group
}

func newMappingCache(size int, positive, negative time.Duration) *mappingCache {
	return &mappingCache{entries: map[string]*list.Element{}, lru: list.New(), size: size, positive: positive, negative: negative}
}
func (c *mappingCache) enabled() bool { return c != nil && c.size > 0 && c.positive > 0 }
func (c *mappingCache) get(host string) (mapping, bool) {
	if !c.enabled() {
		return mapping{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[host]
	if !ok {
		return mapping{}, false
	}
	v := e.Value.(mapping)
	if !time.Now().Before(v.expires) {
		delete(c.entries, host)
		c.lru.Remove(e)
		return mapping{}, false
	}
	c.lru.MoveToFront(e)
	return v, true
}
func (c *mappingCache) epoch() uint64 { c.mu.Lock(); defer c.mu.Unlock(); return c.generation }
func (c *mappingCache) put(v mapping, generation uint64) {
	if !c.enabled() {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if generation != c.generation {
		return
	}
	ttl := c.positive
	if !v.exists {
		ttl = c.negative
	}
	if ttl <= 0 {
		return
	}
	v.expires = time.Now().Add(ttl)
	if e, ok := c.entries[v.host]; ok {
		e.Value = v
		c.lru.MoveToFront(e)
	} else {
		c.entries[v.host] = c.lru.PushFront(v)
	}
	for c.lru.Len() > c.size {
		e := c.lru.Back()
		delete(c.entries, e.Value.(mapping).host)
		c.lru.Remove(e)
	}
}
func (c *mappingCache) clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	c.entries = map[string]*list.Element{}
	c.lru.Init()
}
func (a *App) rawMapping(ctx context.Context, host string) (string, error) {
	_, raw, err := a.mappingForHost(ctx, host)
	return raw, err
}

// An explicit Host mapping wins, including an empty mapping. Listener ports
// otherwise share the site's hostname mapping without changing the request's
// authority, which remains part of the browser proof and Origin checks.
func (a *App) mappingForHost(ctx context.Context, host string) (string, string, error) {
	raw, err := a.rawExactMapping(ctx, host)
	if errors.Is(err, redis.Nil) {
		name, port, splitErr := net.SplitHostPort(host)
		number, portErr := strconv.Atoi(port)
		if splitErr == nil && portErr == nil && name != "" && number > 0 && number <= 65535 {
			raw, err = a.rawExactMapping(ctx, name)
			return name, raw, err
		}
	}
	return host, raw, err
}

func (a *App) rawExactMapping(ctx context.Context, host string) (string, error) {
	if a.Local {
		return a.localValue(ctx, host, false)
	}
	if v, ok := a.cache.get(host); ok && v.hasValue {
		a.cacheHits.Add(1)
		if !v.exists {
			return "", redis.Nil
		}
		return v.raw, nil
	}
	load := func(parent context.Context) (any, error) {
		if v, ok := a.cache.get(host); ok && v.hasValue {
			if !v.exists {
				return "", redis.Nil
			}
			return v.raw, nil
		}
		var epoch uint64
		if a.cache.enabled() {
			epoch = a.cache.epoch()
		}
		bounded, cancel := a.requestContext(parent)
		defer cancel()
		a.cacheMisses.Add(1)
		a.redisOps.Add(1)
		start := time.Now()
		raw, err := a.client.HGet(bounded, a.DomainMap, host).Result()
		a.redisMicros.Add(uint64(time.Since(start).Microseconds()))
		if err != nil && !errors.Is(err, redis.Nil) {
			a.redisErrors.Add(1)
		}
		if a.cache.enabled() && len(raw) <= 64<<10 && (err == nil || errors.Is(err, redis.Nil)) {
			a.cache.put(mapping{host: host, raw: raw, exists: err == nil, hasValue: true}, epoch)
		}
		return raw, err
	}
	if !a.cache.enabled() {
		v, err := load(ctx)
		if err != nil {
			return "", err
		}
		return v.(string), nil
	}
	// The shared lookup has its own bounded lifetime; cancellation by the first
	// caller must not abort requests sharing the same cache miss.
	key := fmt.Sprintf("value:%d:%s", a.cache.epoch(), host)
	ch := a.cache.flights.DoChan(key, func() (any, error) { return load(context.Background()) })
	select {
	case result := <-ch:
		if result.Err != nil {
			return "", result.Err
		}
		return result.Val.(string), nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

type CacheAdmin struct{}

func init() { caddy.RegisterModule(CacheAdmin{}) }
func (CacheAdmin) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{ID: "admin.api.gateway_cache", New: func() caddy.Module { return new(CacheAdmin) }}
}
func (CacheAdmin) Routes() []caddy.AdminRoute {
	return []caddy.AdminRoute{{Pattern: "/gateway/stats", Handler: caddy.AdminHandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		if r.Method != http.MethodGet {
			return caddy.APIError{HTTPStatus: 405, Err: fmt.Errorf("GET required")}
		}
		module, err := caddy.ActiveContext().App("gateway")
		if err != nil {
			return err
		}
		a := module.(*App)
		ops := a.redisOps.Load()
		var average float64
		if ops > 0 {
			average = float64(a.redisMicros.Load()) / float64(ops) / 1000
		}
		writeJSON(w, 200, map[string]any{"requests": a.requests.Load(), "cache_hits": a.cacheHits.Load(), "cache_misses": a.cacheMisses.Load(), "redis_operations": ops, "redis_errors": a.redisErrors.Load(), "redis_average_ms": average, "invalid_mappings": a.invalidMappings.Load(), "reports_rejected": a.reportsRejected.Load(), "reports_deduplicated": a.reportsDeduped.Load()})
		return nil
	})}, {Pattern: "/gateway/cache/clear", Handler: caddy.AdminHandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		if r.Method != http.MethodPost {
			return caddy.APIError{HTTPStatus: http.StatusMethodNotAllowed, Err: fmt.Errorf("POST required")}
		}
		app, err := caddy.ActiveContext().App("gateway")
		if err != nil {
			return err
		}
		app.(*App).cache.clear()
		w.WriteHeader(http.StatusNoContent)
		return nil
	})}}
}

var _ caddy.AdminRouter = (*CacheAdmin)(nil)
