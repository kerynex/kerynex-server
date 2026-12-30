package gateway

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/kerynex/kerynex-server/internal/model"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/redis/go-redis/v9"
)

const agentTokenCacheTTL = 10 * time.Minute

// AgentTokenLookup validates agent tokens for WebSocket auth.
type AgentTokenLookup interface {
	LookupByTokenHash(ctx context.Context, tokenHash string) (*AgentConnConfig, error)
}

// AgentConnConfig contains agent configuration needed by Gateway.
type AgentConnConfig struct {
	AgentUserID  int32
	DeliveryMode sharedv1.AgentDeliveryMode
	IPWhitelist  []string
	Status       sharedv1.AgentStatus
}

// AgentTokenRepo provides the DB lookup needed for cache-miss fallback.
type AgentTokenRepo interface {
	FindByTokenHash(ctx context.Context, tokenHash string) (*model.AgentProfile, error)
}

// RedisWithDBFallbackLookup implements AgentTokenLookup using Redis
// with a PostgreSQL fallback. On cache miss it queries the DB and
// populates the cache for subsequent lookups.
type RedisWithDBFallbackLookup struct {
	rdb    redis.UniversalClient
	agents AgentTokenRepo
}

var _ AgentTokenLookup = (*RedisWithDBFallbackLookup)(nil)

// NewRedisWithDBFallbackLookup creates a new agent token lookup with DB fallback.
func NewRedisWithDBFallbackLookup(rdb redis.UniversalClient, agents AgentTokenRepo) *RedisWithDBFallbackLookup {
	return &RedisWithDBFallbackLookup{rdb: rdb, agents: agents}
}

// LookupByTokenHash retrieves agent config from Redis cache, falling
// back to PostgreSQL on cache miss. On DB hit the result is cached.
func (r *RedisWithDBFallbackLookup) LookupByTokenHash(ctx context.Context, tokenHash string) (*AgentConnConfig, error) {
	cfg, err := r.loadFromCache(ctx, tokenHash)
	if err != nil {
		return nil, err
	}
	if cfg != nil {
		return cfg, nil
	}

	// Cache miss — fall back to DB.
	profile, err := r.agents.FindByTokenHash(ctx, tokenHash)
	if err != nil {
		return nil, fmt.Errorf("db lookup agent token: %w", err)
	}
	if profile == nil {
		return nil, nil
	}

	cfg = &AgentConnConfig{
		AgentUserID:  profile.UserID,
		DeliveryMode: profile.DeliveryMode,
		IPWhitelist:  profile.IPWhitelist,
		Status:       profile.Status,
	}

	r.writeCache(ctx, tokenHash, cfg)
	return cfg, nil
}

func (r *RedisWithDBFallbackLookup) loadFromCache(ctx context.Context, tokenHash string) (*AgentConnConfig, error) {
	key := "agent_token:" + tokenHash
	vals, err := r.rdb.HGetAll(ctx, key).Result()
	if err != nil {
		return nil, fmt.Errorf("hgetall %s: %w", key, err)
	}
	if len(vals) == 0 {
		return nil, nil
	}

	agentUserID, _ := strconv.ParseInt(vals["user_id"], 10, 32)
	deliveryMode, _ := strconv.ParseInt(vals["delivery_mode"], 10, 32)
	status, _ := strconv.ParseInt(vals["status"], 10, 32)

	var ipWhitelist []string
	if raw := vals["ip_whitelist"]; raw != "" {
		ipWhitelist = strings.Split(raw, ",")
	}

	return &AgentConnConfig{
		AgentUserID:  int32(agentUserID),
		DeliveryMode: sharedv1.AgentDeliveryMode(deliveryMode),
		IPWhitelist:  ipWhitelist,
		Status:       sharedv1.AgentStatus(status),
	}, nil
}

func (r *RedisWithDBFallbackLookup) writeCache(ctx context.Context, tokenHash string, cfg *AgentConnConfig) {
	key := "agent_token:" + tokenHash
	fields := map[string]any{
		"user_id":       cfg.AgentUserID,
		"status":        int32(cfg.Status),
		"delivery_mode": int32(cfg.DeliveryMode),
		"ip_whitelist":  strings.Join(cfg.IPWhitelist, ","),
	}
	pipe := r.rdb.Pipeline()
	pipe.HSet(ctx, key, fields)
	pipe.Expire(ctx, key, agentTokenCacheTTL)
	_, _ = pipe.Exec(ctx)
}
