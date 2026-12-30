package agent

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/kerynex/kerynex-server/internal/middleware"
	"github.com/kerynex/kerynex-server/internal/model"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/redis/go-redis/v9"
)

const (
	agentCachePrefix = "agent_token:"
	agentCacheTTL    = 10 * time.Minute
)

// AgentTokenRepo provides the token lookup needed by the validator.
type AgentTokenRepo interface {
	FindByTokenHash(ctx context.Context, tokenHash string) (*model.AgentProfile, error)
}

// TokenValidator implements middleware.Validator for Agent Token
// authentication. It validates kxa_ prefixed tokens by
// looking up the SHA-256 hash in Redis (hot cache) with a PostgreSQL
// fallback.
type TokenValidator struct {
	agents AgentTokenRepo
	rdb    redis.UniversalClient
}

var _ middleware.Validator = (*TokenValidator)(nil)

// NewTokenValidator creates a new open API token validator.
func NewTokenValidator(agents AgentTokenRepo, rdb redis.UniversalClient) *TokenValidator {
	return &TokenValidator{agents: agents, rdb: rdb}
}

// agentAuthInfo holds the minimal fields needed for agent token
// validation. Used for both DB lookup results and Redis cache entries,
// avoiding confusion with the full model.AgentProfile.
type agentAuthInfo struct {
	UserID       int32
	Status       sharedv1.AgentStatus
	DeliveryMode sharedv1.AgentDeliveryMode
	IPWhitelist  []string
}

// Validate authenticates an agent token and returns the caller identity.
func (v *TokenValidator) Validate(ctx context.Context, token string) (middleware.Identity, error) {
	if !strings.HasPrefix(token, agentTokenPrefix) {
		return middleware.Identity{}, kxerr.ErrInvalidToken
	}

	tokenHash := hashToken(token)

	a, err := v.loadFromCache(ctx, tokenHash)
	if err != nil {
		return middleware.Identity{}, err
	}

	if a == nil {
		profile, err := v.agents.FindByTokenHash(ctx, tokenHash)
		if err != nil {
			return middleware.Identity{}, fmt.Errorf("find agent by token hash: %w", err)
		}
		if profile == nil {
			return middleware.Identity{}, kxerr.ErrInvalidToken
		}
		a = &agentAuthInfo{
			UserID:       profile.UserID,
			Status:       profile.Status,
			DeliveryMode: profile.DeliveryMode,
			IPWhitelist:  profile.IPWhitelist,
		}
		v.writeCache(ctx, tokenHash, a)
	}

	switch a.Status {
	case sharedv1.AgentStatus_AGENT_STATUS_ACTIVE:
		// OK
	case sharedv1.AgentStatus_AGENT_STATUS_DELETED:
		return middleware.Identity{}, kxerr.ErrAgentDeleted
	default:
		return middleware.Identity{}, kxerr.ErrInvalidToken
	}

	if len(a.IPWhitelist) > 0 {
		clientIP := middleware.ClientIPFromContext(ctx)
		if clientIP != "" && !matchIPWhitelist(clientIP, a.IPWhitelist) {
			return middleware.Identity{}, kxerr.ErrIPNotAllowed
		}
	}

	return middleware.Identity{
		UserID:    a.UserID,
		TokenType: middleware.TokenTypeAgent,
	}, nil
}

// ClearCache removes the cached entry for a token hash.
func (v *TokenValidator) ClearCache(ctx context.Context, tokenHash string) {
	v.rdb.Del(ctx, agentCachePrefix+tokenHash)
}

func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return fmt.Sprintf("%x", h)
}

func (v *TokenValidator) loadFromCache(ctx context.Context, tokenHash string) (*agentAuthInfo, error) {
	key := agentCachePrefix + tokenHash
	vals, err := v.rdb.HGetAll(ctx, key).Result()
	if err != nil {
		return nil, fmt.Errorf("redis hgetall agent cache: %w", err)
	}
	if len(vals) == 0 {
		return nil, nil
	}
	return deserializeAgentCache(vals), nil
}

func (v *TokenValidator) writeCache(ctx context.Context, tokenHash string, a *agentAuthInfo) {
	key := agentCachePrefix + tokenHash
	fields := map[string]any{
		"user_id":       a.UserID,
		"status":        int32(a.Status),
		"delivery_mode": int32(a.DeliveryMode),
		"ip_whitelist":  strings.Join(a.IPWhitelist, ","),
	}
	pipe := v.rdb.Pipeline()
	pipe.HSet(ctx, key, fields)
	pipe.Expire(ctx, key, agentCacheTTL)
	_, _ = pipe.Exec(ctx)
}

func deserializeAgentCache(vals map[string]string) *agentAuthInfo {
	a := &agentAuthInfo{}
	if uid, ok := vals["user_id"]; ok {
		var id int32
		if _, err := fmt.Sscanf(uid, "%d", &id); err == nil {
			a.UserID = id
		}
	}
	if s, ok := vals["status"]; ok {
		var status int32
		if _, err := fmt.Sscanf(s, "%d", &status); err == nil {
			a.Status = sharedv1.AgentStatus(status)
		}
	}
	if dm, ok := vals["delivery_mode"]; ok {
		var mode int32
		if _, err := fmt.Sscanf(dm, "%d", &mode); err == nil {
			a.DeliveryMode = sharedv1.AgentDeliveryMode(mode)
		}
	}
	if wl, ok := vals["ip_whitelist"]; ok && wl != "" {
		a.IPWhitelist = strings.Split(wl, ",")
	}
	return a
}

func matchIPWhitelist(clientIP string, whitelist []string) bool {
	ip := net.ParseIP(clientIP)
	if ip == nil {
		return false
	}
	for _, entry := range whitelist {
		if strings.Contains(entry, "/") {
			_, cidr, err := net.ParseCIDR(entry)
			if err == nil && cidr.Contains(ip) {
				return true
			}
		} else if net.ParseIP(entry) != nil && entry == clientIP {
			return true
		}
	}
	return false
}
