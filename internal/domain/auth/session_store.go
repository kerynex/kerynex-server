package auth

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	"github.com/redis/go-redis/v9"
)

// SessionStore defines operations for managing access/refresh token
// sessions, login rate limiting, and verification code sessions.
type SessionStore interface {
	CreateSession(ctx context.Context, tokenHash string, data sessionData, ttl time.Duration) error
	CreateRefresh(ctx context.Context, tokenHash string, userID int32, deviceID string, ttl time.Duration) error
	ValidateRefresh(ctx context.Context, token string) (userID int32, deviceID string, err error)
	DeleteSession(ctx context.Context, tokenHash string) error
	DeleteRefresh(ctx context.Context, tokenHash string) error

	CheckLoginLocked(ctx context.Context, identityType, identityValue string) (bool, error)
	IncrLoginFailure(ctx context.Context, identityType, identityValue string) error
	ClearLoginFailure(ctx context.Context, identityType, identityValue string) error

	CheckRefreshRateLimit(ctx context.Context, userID int32) error

	CreateVerifySession(ctx context.Context, code, identity, identityType string) (string, error)
	ValidateVerifyCode(ctx context.Context, verifyToken, code string) (identity, identityType string, err error)
	DeleteVerifySession(ctx context.Context, token, identity string)

	CreateResetVerifySession(ctx context.Context, code, identity, identityType string, userID int32) (string, error)
	ValidateResetVerifyCode(ctx context.Context, verifyToken, code string) (int32, error)
	DeleteResetVerifySession(ctx context.Context, token, identity string)
	CreateResetToken(ctx context.Context, userID int32) (string, error)
	ValidateResetToken(ctx context.Context, token string) (int32, error)
}

// RedisSessionStore keeps sessions in Redis and verification budgets in PostgreSQL.
type RedisSessionStore struct {
	DevelopmentFixedCode bool
	pg                   *pgxpool.Pool
	rdb                  redis.UniversalClient
}

var _ SessionStore = (*RedisSessionStore)(nil)

// NewSessionStore creates a new RedisSessionStore.
func NewSessionStore(rdb redis.UniversalClient, pg *pgxpool.Pool) *RedisSessionStore {
	return &RedisSessionStore{rdb: rdb, pg: pg}
}

// sessionData is the Redis hash value for an access token session.
type sessionData struct {
	SessionID string
	UserID    int32
	DeviceID  string
}

// CreateSession stores an access token session in Redis with the
// given TTL. The token hash is used as the key.
func (s *RedisSessionStore) CreateSession(ctx context.Context, tokenHash string, data sessionData, ttl time.Duration) error {
	key := SessionKey(tokenHash)
	fields := map[string]any{
		"user_id":   data.UserID,
		"device_id": data.DeviceID, "session_id": data.SessionID,
	}
	pipe := s.rdb.Pipeline()
	pipe.HSet(ctx, key, fields)
	pipe.Expire(ctx, key, ttl)
	_, err := pipe.Exec(ctx)
	if err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	return nil
}

// CreateRefresh stores a refresh token session in Redis.
func (s *RedisSessionStore) CreateRefresh(ctx context.Context, tokenHash string, userID int32, deviceID string, ttl time.Duration) error {
	key := RefreshKey(tokenHash)
	fields := map[string]any{
		"user_id":   userID,
		"device_id": deviceID,
	}
	pipe := s.rdb.Pipeline()
	pipe.HSet(ctx, key, fields)
	pipe.Expire(ctx, key, ttl)
	_, err := pipe.Exec(ctx)
	if err != nil {
		return fmt.Errorf("create refresh: %w", err)
	}
	return nil
}

// ValidateRefresh looks up a refresh token and returns user/device info.
// Returns an error if the token is not found (expired or revoked).
func (s *RedisSessionStore) ValidateRefresh(ctx context.Context, token string) (userID int32, deviceID string, err error) {
	hash := HashToken(token)
	key := RefreshKey(hash)

	vals, err := s.rdb.HGetAll(ctx, key).Result()
	if err != nil {
		return 0, "", fmt.Errorf("redis hgetall: %w", err)
	}
	if len(vals) == 0 {
		return 0, "", kxerr.ErrRefreshInvalid
	}

	uid, _ := strconv.ParseInt(vals["user_id"], 10, 32)
	return int32(uid), vals["device_id"], nil
}

// DeleteSession removes an access token session from Redis.
func (s *RedisSessionStore) DeleteSession(ctx context.Context, tokenHash string) error {
	return s.rdb.Del(ctx, SessionKey(tokenHash)).Err()
}

// DeleteRefresh removes a refresh token session from Redis.
func (s *RedisSessionStore) DeleteRefresh(ctx context.Context, tokenHash string) error {
	return s.rdb.Del(ctx, RefreshKey(tokenHash)).Err()
}

// loginFailKey returns the Redis key for tracking login failures.
func loginFailKey(identityType, identityValue string) string {
	return "login_fail:" + identityType + ":" + identityValue
}

const (
	maxLoginAttempts = 10
	loginLockoutTTL  = 30 * time.Minute
)

// CheckLoginLocked returns true if the identity is locked due to
// too many failed login attempts.
func (s *RedisSessionStore) CheckLoginLocked(ctx context.Context, identityType, identityValue string) (bool, error) {
	key := loginFailKey(identityType, identityValue)
	val, err := s.rdb.Get(ctx, key).Int()
	if errors.Is(err, redis.Nil) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check login lock: %w", err)
	}
	return val >= maxLoginAttempts, nil
}

// IncrLoginFailure increments the failed login counter for an identity.
// Uses ExpireNX so the 30-minute window starts from the first failure
// and is not extended by subsequent attempts.
func (s *RedisSessionStore) IncrLoginFailure(ctx context.Context, identityType, identityValue string) error {
	key := loginFailKey(identityType, identityValue)
	pipe := s.rdb.Pipeline()
	pipe.Incr(ctx, key)
	pipe.ExpireNX(ctx, key, loginLockoutTTL)
	_, err := pipe.Exec(ctx)
	if err != nil {
		return fmt.Errorf("incr login failure: %w", err)
	}
	return nil
}

// ClearLoginFailure removes the failed login counter after a
// successful login.
func (s *RedisSessionStore) ClearLoginFailure(ctx context.Context, identityType, identityValue string) error {
	return s.rdb.Del(ctx, loginFailKey(identityType, identityValue)).Err()
}

const (
	maxRefreshPerMinute = 10
	refreshRateLimitTTL = time.Minute
)

// CheckRefreshRateLimit enforces a per-user rate limit on token refresh.
// Returns ErrRefreshRateLimited if the limit is exceeded.
func (s *RedisSessionStore) CheckRefreshRateLimit(ctx context.Context, userID int32) error {
	key := fmt.Sprintf("refresh_rl:%d", userID)
	pipe := s.rdb.Pipeline()
	incrCmd := pipe.Incr(ctx, key)
	pipe.ExpireNX(ctx, key, refreshRateLimitTTL)
	_, err := pipe.Exec(ctx)
	if err != nil {
		return fmt.Errorf("check refresh rate limit: %w", err)
	}
	if incrCmd.Val() > int64(maxRefreshPerMinute) {
		return kxerr.ErrRefreshRateLimited
	}
	return nil
}
