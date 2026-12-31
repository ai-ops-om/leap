package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
)

// LocalSite is the single-machine equivalent of the two domain_map hashes.
// Only the storage boundary differs. Both backends feed the same entry handler.
type LocalSite struct {
	Targets        []string
	FallbackURLs   []string
	FallbackSource string
}

type LocalObserver func(domain, ip string, failed []string)

// Published routes and all their slices remain immutable for in-flight requests.
type localRoute struct {
	site                     LocalSite
	raw, fallback, revision  string
	targets, fallbackTargets []string
	ignored                  int
}

type localRoutes struct {
	records map[string]*localRoute
	admin   string
	observe LocalObserver
}

func (v *localRoute) matches(s LocalSite) bool {
	return v != nil && slices.Equal(v.site.Targets, s.Targets) && v.site.FallbackSource == s.FallbackSource && slices.Equal(v.site.FallbackURLs, s.FallbackURLs)
}

func prepareRoute(host string, site LocalSite) (*localRoute, error) {
	site.Targets = slices.Clone(site.Targets)
	site.FallbackURLs = slices.Clone(site.FallbackURLs)
	raw, err := json.Marshal(site.Targets)
	if err != nil {
		return nil, err
	}
	if len(site.Targets) == 0 {
		raw = []byte("[]")
	}
	urls, ignored, err := parseTargets(string(raw))
	if err != nil {
		return nil, fmt.Errorf("gateway: invalid local site %s: %w", host, err)
	}
	sum := sha256.Sum256(raw)
	r := &localRoute{site: site, raw: string(raw), targets: urls, ignored: ignored, revision: hex.EncodeToString(sum[:])}
	if len(site.FallbackURLs) > 0 || site.FallbackSource != "" {
		fallback, err := json.Marshal(fallbackConfig{URLs: site.FallbackURLs, Source: site.FallbackSource})
		if err != nil || len(fallback) > 16<<10 || len(site.FallbackURLs) > 8 {
			return nil, fmt.Errorf("gateway: invalid fallback for %s", host)
		}
		r.fallback = string(fallback)
		r.fallbackTargets, _, err = parseFallback(r.fallback, host, host)
		if err != nil {
			return nil, err
		}
	}
	return r, nil
}

func (a *App) ReplaceLocalSites(sites map[string]LocalSite, admin string, observe LocalObserver) error {
	if !a.Local {
		return errors.New("gateway: local site storage is disabled")
	}
	routes := &localRoutes{records: make(map[string]*localRoute, len(sites)), admin: admin, observe: observe}
	old := a.local.Load()
	for host, site := range sites {
		if old != nil && old.records[host].matches(site) {
			routes.records[host] = old.records[host]
			continue
		}
		v, err := prepareRoute(host, site)
		if err != nil {
			return err
		}
		routes.records[host] = v
	}
	a.local.Store(routes)
	return nil
}

// UpdateLocalSite is serialized by the owner just like ReplaceLocalSites.
// Only the map of pointers is copied. A status-only change needs no publication.
func (a *App) UpdateLocalSite(host string, site *LocalSite) error {
	old := a.local.Load()
	if old == nil {
		return errors.New("local routes not initialized")
	}
	v := old.records[host]
	if site == nil && v == nil || site != nil && v.matches(*site) {
		return nil
	}
	next := *old
	next.records = maps.Clone(old.records)
	if site == nil {
		delete(next.records, host)
	} else {
		prepared, err := prepareRoute(host, *site)
		if err != nil {
			return err
		}
		next.records[host] = prepared
	}
	a.local.Store(&next)
	return nil
}

type localSnapshotKey struct{}

func (a *App) snapshot(ctx context.Context) *localRoutes {
	if routes, ok := ctx.Value(localSnapshotKey{}).(*localRoutes); ok {
		return routes
	}
	return a.local.Load()
}

func (a *App) route(ctx context.Context, site string) *localRoute {
	if a.Local {
		if routes := a.snapshot(ctx); routes != nil {
			return routes.records[site]
		}
	}
	return nil
}

func (a *App) localValue(ctx context.Context, host string) (string, error) {
	if item := a.route(ctx, host); item != nil {
		return item.raw, nil
	}
	return "", errMissing
}

func (a *App) targets(ctx context.Context, site, raw string) ([]string, int, error) {
	if v := a.route(ctx, site); v != nil && v.raw == raw {
		return v.targets, v.ignored, nil
	}
	return parseTargets(raw)
}

func (a *App) count(ctx context.Context, site, ip string, failed []string) {
	if a.Local {
		if routes := a.snapshot(ctx); routes != nil && routes.observe != nil {
			routes.observe(site, ip, failed)
		}
	}
}

func (a *App) ping(ctx context.Context) error {
	if a.Local {
		if a.local.Load() == nil {
			return errors.New("site storage is not ready")
		}
		return nil
	}
	return a.client.Check(ctx)
}
