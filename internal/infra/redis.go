package infra

import (
	"context"
	"crypto/tls"
	"fmt"

	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/redis/go-redis/v9"
)

// NewRedis creates a Redis client. It uses ClusterClient when multiple
// addresses are provided, and a single-node Client otherwise.
func NewRedis(ctx context.Context, cfg config.RedisConfig) (redis.UniversalClient, error) {
	opts := &redis.UniversalOptions{
		Addrs:    cfg.Addrs,
		Username: cfg.Username,
		Password: cfg.Password,
		DB:       cfg.DB,
	}
	if cfg.UseTLS {
		opts.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12} //nolint:gosec // server cert validated by default
	}
	client := redis.NewUniversalClient(opts)
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("ping redis: %w", err)
	}
	return client, nil
}
