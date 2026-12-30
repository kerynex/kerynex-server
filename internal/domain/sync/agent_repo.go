package sync

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
)

const (
	agentCfgPrefix = "agent_cfg:"
	agentCfgTTL    = 10 * time.Minute
)

// AgentRepo provides agent delivery config lookups for push routing.
// It reads from Redis cache first, falling back to PostgreSQL on miss.
type AgentRepo struct {
	pool *pgxpool.Pool
	rdb  redis.UniversalClient
}

// NewAgentRepo creates a new agent repository for Sync.
func NewAgentRepo(pool *pgxpool.Pool, rdb redis.UniversalClient) *AgentRepo {
	return &AgentRepo{pool: pool, rdb: rdb}
}

// GetAgentConfig returns the delivery configuration for an agent.
// Returns nil if the user is not an agent.
func (r *AgentRepo) GetAgentConfig(ctx context.Context, agentUserID int32) (*AgentConfig, error) {
	// Try Redis cache first.
	cfg, err := r.loadFromCache(ctx, agentUserID)
	if err == nil && cfg != nil {
		return cfg, nil
	}

	// Cache miss — query PostgreSQL.
	cfg, err = r.loadFromDB(ctx, agentUserID)
	if err != nil {
		return nil, err
	}
	if cfg == nil {
		return nil, nil
	}

	r.writeCache(ctx, agentUserID, cfg)
	return cfg, nil
}

func (r *AgentRepo) loadFromCache(ctx context.Context, agentUserID int32) (*AgentConfig, error) {
	key := fmt.Sprintf("%s%d", agentCfgPrefix, agentUserID)
	vals, err := r.rdb.HGetAll(ctx, key).Result()
	if err != nil {
		return nil, err
	}
	if len(vals) == 0 {
		return nil, nil
	}

	dm, _ := strconv.ParseInt(vals["delivery_mode"], 10, 32)
	mode := sharedv1.AgentDeliveryMode(dm)
	if mode == sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_UNSPECIFIED {
		mode = sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBHOOK
	}

	return &AgentConfig{
		DeliveryMode: mode,
		WebhookURL:   vals["webhook_url"],
		SecretKey:    vals["secret_key"],
	}, nil
}

func (r *AgentRepo) writeCache(ctx context.Context, agentUserID int32, cfg *AgentConfig) {
	key := fmt.Sprintf("%s%d", agentCfgPrefix, agentUserID)
	fields := map[string]any{
		"delivery_mode": int32(cfg.DeliveryMode),
		"webhook_url":   cfg.WebhookURL,
		"secret_key":    cfg.SecretKey,
	}
	pipe := r.rdb.Pipeline()
	pipe.HSet(ctx, key, fields)
	pipe.Expire(ctx, key, agentCfgTTL)
	_, _ = pipe.Exec(ctx)
}

func (r *AgentRepo) loadFromDB(ctx context.Context, agentUserID int32) (*AgentConfig, error) {
	q := `SELECT delivery_mode, webhook_url, secret_key FROM agent_profiles WHERE user_id = $1`
	var cfg AgentConfig
	err := r.pool.QueryRow(ctx, q, agentUserID).Scan(&cfg.DeliveryMode, &cfg.WebhookURL, &cfg.SecretKey)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("get agent config: %w", err)
	}
	if cfg.DeliveryMode == sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_UNSPECIFIED {
		cfg.DeliveryMode = sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBHOOK
	}
	return &cfg, nil
}
