package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/redis/go-redis/v9"
)

// LocalSite is the single-machine equivalent of the two domain_map hashes.
// Only the storage boundary differs. Both backends feed the same entry handler.
type LocalSite struct {
	Targets        []string
	FallbackURLs   []string
	FallbackSource string
}

type LocalObserver func(domain, ip string, failed []string)
type localRoutes struct {
	records   map[string]string
	fallbacks map[string]string
	admin     string
	observe   LocalObserver
}

func (a *App) ReplaceLocalSites(sites map[string]LocalSite, admin string, observe LocalObserver) error {
	if !a.Local {
		return errors.New("gateway: local site storage is disabled")
	}
	routes := &localRoutes{records: make(map[string]string, len(sites)), fallbacks: map[string]string{}, admin: admin, observe: observe}
	for host, site := range sites {
		raw, err := json.Marshal(site.Targets)
		if err != nil {
			return err
		}
		if len(site.Targets) == 0 {
			raw = []byte("[]")
		}
		if _, _, err = parseTargets(string(raw)); err != nil {
			return fmt.Errorf("gateway: invalid local site %s: %w", host, err)
		}
		routes.records[host] = string(raw)
		if len(site.FallbackURLs) > 0 || site.FallbackSource != "" {
			fallback, err := json.Marshal(fallbackConfig{URLs: site.FallbackURLs, Source: site.FallbackSource})
			if err != nil || len(fallback) > 16<<10 || len(site.FallbackURLs) > 8 {
				return fmt.Errorf("gateway: invalid fallback for %s", host)
			}
			routes.fallbacks[host] = string(fallback)
		}
	}
	a.local.Store(routes)
	return nil
}

type localSnapshotKey struct{}

func (a *App) snapshot(ctx context.Context) *localRoutes {
	if routes, ok := ctx.Value(localSnapshotKey{}).(*localRoutes); ok {
		return routes
	}
	return a.local.Load()
}
func (a *App) localValue(ctx context.Context, host string, fallback bool) (string, error) {
	routes := a.snapshot(ctx)
	if routes == nil {
		return "", redis.Nil
	}
	m := routes.records
	if fallback {
		m = routes.fallbacks
	}
	if value, ok := m[host]; ok {
		return value, nil
	}
	return "", redis.Nil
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
	return a.client.Ping(ctx).Err()
}
