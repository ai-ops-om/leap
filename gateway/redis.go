//go:build !leap_local

package gateway

import (
	"crypto/tls"
	"fmt"
	"net"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/ai-ops-om/leap/gateway/internal/redisstore"
)

func (a *App) openRemote() error {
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
	a.client = redisstore.Client{Client: redis.NewClient(opts), Missing: errMissing}
	return nil
}
