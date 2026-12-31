package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/redis/go-redis/v9"
	"net/url"
	"strings"
)

type fallbackConfig struct {
	URLs   []string `json:"urls,omitempty"`
	Source string   `json:"source,omitempty"`
}

// The existing domain_map format is unchanged. Referenced sites contribute only
// its entry URL, so the referenced site runs its own target selection.
func (a *App) fallbackTargets(ctx context.Context, host string) ([]string, string, error) {
	site, _, err := a.mappingForHost(ctx, host)
	if err != nil {
		return nil, "", err
	}
	ctx, cancel := a.requestContext(ctx)
	defer cancel()
	cacheKey := "fallback\x00" + site
	raw := ""
	if a.Local {
		raw, err = a.localValue(ctx, site, true)
		if err != nil && !errors.Is(err, redis.Nil) {
			return nil, "", err
		}
	} else if cached, ok := a.cache.get(cacheKey); ok {
		raw = cached.raw
	} else {
		value, err := a.client.HGet(ctx, a.DomainMap+"_fallbacks", site).Result()
		if err != nil && !errors.Is(err, redis.Nil) {
			return nil, "", err
		}
		raw = value
		if a.cache.enabled() {
			a.cache.put(mapping{host: cacheKey, raw: raw, exists: err == nil, hasValue: true}, a.cache.epoch())
		}
	}
	if raw == "" {
		return nil, "", nil
	}
	var config fallbackConfig
	if len(raw) > 16<<10 || json.Unmarshal([]byte(raw), &config) != nil || len(config.URLs) > 8 {
		return nil, "", fmt.Errorf("invalid fallback configuration")
	}
	values := append([]string{}, config.URLs...)
	revision := raw
	if config.Source != "" {
		if config.Source == host || config.Source == site {
			return nil, "", fmt.Errorf("fallback source refers to itself")
		}
		// Keep the selected site as the destination. Do not expose or copy its
		// ordinary targets into this site's fallback batch.
		values = append(values, "https://"+config.Source)

	}
	encoded, _ := json.Marshal(values)
	targets, _, err := parseTargets(string(encoded))
	if err != nil {
		return nil, "", err
	}
	filtered := []string{}
	for _, target := range targets {
		address, _ := url.Parse(target)
		if address != nil && !sameFallbackHost(address.Host, host) {
			filtered = append(filtered, target)
		}
	}
	return filtered, revision, nil
}

func sameFallbackHost(a, b string) bool {
	canonical := func(host string) string {
		u, err := url.Parse("//" + host)
		if err != nil {
			return strings.ToLower(host)
		}
		port := u.Port()
		if port == "" || port == "80" || port == "443" {
			return strings.ToLower(u.Hostname())
		}
		return strings.ToLower(u.Host)
	}
	return canonical(a) == canonical(b)
}
