// Package redisstore adapts legacy Caddy gateway configurations. Standalone
// builds don't import it. Tests also use it against an in-memory Redis.
package redisstore

import (
	"context"

	"github.com/redis/go-redis/v9"
)

type Client struct {
	*redis.Client
	Missing error
}

func (c Client) GetMapping(ctx context.Context, key, field string) (string, error) {
	v, err := c.HGet(ctx, key, field).Result()
	if err == redis.Nil {
		return "", c.Missing
	}
	return v, err
}

func (c Client) ExistsMapping(ctx context.Context, key, field string) (bool, error) {
	return c.HExists(ctx, key, field).Result()
}

func (c Client) Check(ctx context.Context) error { return c.Ping(ctx).Err() }
