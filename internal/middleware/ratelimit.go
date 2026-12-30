package middleware

import (
	"context"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"github.com/redis/go-redis/v9"
)

// RateLimitConfig holds rate limiter parameters.
type RateLimitConfig struct {
	// Maximum requests per window per IP.
	MaxRequests int
	// Sliding window duration.
	Window time.Duration
}

// NewRateLimitInterceptor creates a Connect RPC unary interceptor that
// enforces per-IP rate limiting using a Redis sliding window counter.
// Requests exceeding the limit receive CodeResourceExhausted.
//
// Skip-auth endpoints (e.g. GetClientConfig) are still rate-limited
// to prevent abuse of unauthenticated endpoints.
func NewRateLimitInterceptor(rdb redis.UniversalClient, cfg RateLimitConfig) connect.UnaryInterceptorFunc {
	if cfg.MaxRequests <= 0 {
		cfg.MaxRequests = 200
	}
	if cfg.Window <= 0 {
		cfg.Window = time.Minute
	}

	return func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			ip := extractClientIP(req.Header(), req.Peer().Addr)
			if ip == "" {
				return next(ctx, req)
			}

			key := fmt.Sprintf("rl:%s", ip)
			count, err := rdb.Incr(ctx, key).Result()
			if err != nil {
				return next(ctx, req)
			}
			if count == 1 {
				rdb.Expire(ctx, key, cfg.Window)
			}
			if count > int64(cfg.MaxRequests) {
				return nil, connect.NewError(connect.CodeResourceExhausted, fmt.Errorf("rate limit exceeded"))
			}

			return next(ctx, req)
		}
	}
}
