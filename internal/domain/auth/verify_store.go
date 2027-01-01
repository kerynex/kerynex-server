package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"

	kxerr "github.com/kerynex/kerynex-proto/errors"
	"github.com/kerynex/kerynex-x/kxlog"
	"github.com/redis/go-redis/v9"
)

// Verification code parameters.
const (
	verifyCodeLen     = 6
	verifySessionTTL  = 5 * time.Minute
	verifyCooldownTTL = 60 * time.Second
	verifyDailyLimit  = 10
	verifyMaxAttempts = 5
	resetTokenTTL     = 10 * time.Minute
	resetVerifyPrefix = "reset_verify{codes}:"
	resetTokenPrefix  = "reset:"
	verifyPrefix      = "verify{codes}:"
)

// GenerateVerifyCode generates a cryptographically random 6-digit code.
func GenerateVerifyCode() (string, error) {
	maxCode := new(big.Int).Exp(big.NewInt(10), big.NewInt(verifyCodeLen), nil)
	n, err := rand.Int(rand.Reader, maxCode)
	if err != nil {
		return "", fmt.Errorf("generate verify code: %w", err)
	}
	return fmt.Sprintf("%0*d", verifyCodeLen, n), nil
}

func generateVerifyToken() (string, error) {
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate verify token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func (s *RedisSessionStore) CreateVerifySession(ctx context.Context, code, identity, identityType string) (string, error) {
	return s.createCodeSession(ctx, verifyPrefix, identity, map[string]any{
		"code":          code,
		"identity":      identity,
		"identity_type": identityType,
		"attempts":      0,
		"created_at":    time.Now().Unix(),
	})
}

func (s *RedisSessionStore) CreateResetVerifySession(ctx context.Context, code, identity, identityType string, userID int32) (string, error) {
	return s.createCodeSession(ctx, resetVerifyPrefix, identity, map[string]any{
		"code":          code,
		"identity":      identity,
		"identity_type": identityType,
		"user_id":       userID,
		"attempts":      0,
		"created_at":    time.Now().Unix(),
	})
}

func (s *RedisSessionStore) ValidateVerifyCode(ctx context.Context, verifyToken, code string) (identity, identityType string, err error) {
	vals, err := s.validateCode(ctx, verifyPrefix+verifyToken, code)
	if err != nil {
		return "", "", err
	}
	return vals["identity"], vals["identity_type"], nil
}

func (s *RedisSessionStore) ValidateResetVerifyCode(ctx context.Context, verifyToken, code string) (int32, error) {
	vals, err := s.validateCode(ctx, resetVerifyPrefix+verifyToken, code)
	if err != nil {
		return 0, err
	}
	userID, _ := strconv.ParseInt(vals["user_id"], 10, 32)
	return int32(userID), nil
}

func (s *RedisSessionStore) DeleteVerifySession(ctx context.Context, token, identity string) {
	s.deleteCodeSession(ctx, verifyPrefix+token, identity)
}

func (s *RedisSessionStore) DeleteResetVerifySession(ctx context.Context, token, identity string) {
	s.deleteCodeSession(ctx, resetVerifyPrefix+token, identity)
}

// ── shared internals ──

// Only the short-lived code session lives in Redis. Its random token is never
// returned to the caller unless the durable budget transaction commits.
func (s *RedisSessionStore) createCodeSession(ctx context.Context, prefix, identity string, fields map[string]any) (string, error) {
	token, err := generateVerifyToken()
	if err != nil {
		return "", err
	}
	key := prefix + token
	if receipt, ok := ctx.Value(deletionReceiptKey{}).(string); ok {
		digest := sha256.Sum256([]byte(receipt))
		fields["receipt_hash"] = digest[:]
	}
	fields["code"] = fmt.Sprintf("%x", sha256.Sum256([]byte(token+":"+fields["code"].(string))))
	_, err = s.rdb.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.HSet(ctx, key, fields)
		pipe.Expire(ctx, key, verifySessionTTL)
		return nil
	})
	if err != nil {
		return "", err
	}
	if !s.DevelopmentFixedCode {
		if err = s.reserveVerification(ctx, identity, token); err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			_ = s.rdb.Del(cleanup, key).Err()
			return "", err
		}
	}
	return token, nil
}

// Validate and consume in one operation, even across concurrent servers.
func (s *RedisSessionStore) validateCode(ctx context.Context, key, code string) (map[string]string, error) {
	_, token, _ := strings.Cut(key, ":")
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(token+":"+code)))
	vals, err := s.rdb.Eval(ctx, `
 local hash=redis.call('hget',KEYS[1],'code')
 if not hash then return {'expired'} end
 if tonumber(redis.call('hget',KEYS[1],'attempts'))>=tonumber(ARGV[2]) then
   redis.call('del',KEYS[1]); return {'limit'}
 end
 if hash~=ARGV[1] then return {'bad',tostring(ARGV[2]-redis.call('hincrby',KEYS[1],'attempts',1))} end
 local v=redis.call('hmget',KEYS[1],'identity','identity_type','user_id','receipt_hash')
 redis.call('del',KEYS[1])
 return {'ok',v[1],v[2],v[3] or '',v[4] or ''}`, []string{key}, digest, verifyMaxAttempts).StringSlice()
	if err != nil {
		return nil, err
	}
	switch vals[0] {
	case "limit":
		return nil, kxerr.ErrVerifyCodeTooManyAttempts
	case "bad":
		return nil, kxerr.ErrVerifyCodeInvalid.WithMeta("attempts_remaining", vals[1])
	case "ok":
		return map[string]string{"identity": vals[1], "identity_type": vals[2], "user_id": vals[3], "receipt_hash": vals[4]}, nil
	default:
		return nil, kxerr.ErrVerifyTokenExpired
	}
}

func (s *RedisSessionStore) deleteCodeSession(ctx context.Context, key, identity string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if n, err := s.rdb.Del(ctx, key).Result(); err == nil && n == 1 && !s.DevelopmentFixedCode {
		_, token, _ := strings.Cut(key, ":")
		if err := s.refundVerification(ctx, identity, token); err != nil {
			kxlog.Warn("verification budget refund failed")
		}
	}
}

// ── reset token ──

func (s *RedisSessionStore) CreateResetToken(ctx context.Context, userID int32) (string, error) {
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate reset token: %w", err)
	}
	token := base64.RawURLEncoding.EncodeToString(raw)

	key := resetTokenPrefix + token
	pipe := s.rdb.Pipeline()
	pipe.HSet(ctx, key, map[string]any{"user_id": userID, "used": 0})
	pipe.Expire(ctx, key, resetTokenTTL)
	if _, err := pipe.Exec(ctx); err != nil {
		return "", fmt.Errorf("create reset token: %w", err)
	}
	return token, nil
}

func (s *RedisSessionStore) ValidateResetToken(ctx context.Context, token string) (int32, error) {
	key := resetTokenPrefix + token
	id, err := s.rdb.Eval(ctx, `local id=redis.call('hget',KEYS[1],'user_id'); redis.call('del',KEYS[1]); return id`, []string{key}).Int64()
	if errors.Is(err, redis.Nil) {
		return 0, kxerr.ErrResetTokenInvalid
	}
	if err != nil {
		return 0, err
	}
	if id <= 0 || id > 1<<31-1 {
		return 0, kxerr.ErrResetTokenInvalid
	}
	return int32(id), nil
}
