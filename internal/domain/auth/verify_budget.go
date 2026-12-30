package auth

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	"github.com/kerynex/kerynex-server/internal/middleware"
	"github.com/kerynex/kerynex-x/kxlog"
)

const (
	budgetLock        = "SELECT pg_advisory_xact_lock(729181003)"
	verifyIPLimit     = 20
	verifyIPWindow    = 10 * time.Minute
	verifyGlobalLimit = 1000
)

func budgetDigest(scope, value string) []byte {
	sum := sha256.Sum256([]byte(scope + "\x00" + value))
	return sum[:]
}

// Reserve all three quotas before delivery. Take locks in the same order on
// every instance and never hold a database connection during SMTP or Redis IO.
func (s *RedisSessionStore) reserveVerification(ctx context.Context, identity, token string) error {
	if s.pg == nil {
		return errors.New("verification budget store unavailable")
	}
	return pgx.BeginFunc(ctx, s.pg, func(tx pgx.Tx) error {
		// Serialize the short global reservation, including midnight rollover.
		if _, err := tx.Exec(ctx, budgetLock); err != nil {
			return err
		}
		var now time.Time
		if err := tx.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
			return err
		}
		midnight := now.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
		for _, b := range []struct {
			scope string
			value string
			limit int
			end   time.Time
		}{
			{"global", "", verifyGlobalLimit, midnight},
			{"ip", middleware.ClientIPFromContext(ctx), verifyIPLimit, now.Add(verifyIPWindow)},
			{"identity", strings.ToLower(identity), verifyDailyLimit, midnight},
		} {
			key := budgetDigest(b.scope, b.value)
			var until *time.Time
			var owner []byte
			if b.scope == "identity" {
				end := now.Add(verifyCooldownTTL)
				until = &end
				owner = budgetDigest("owner", token)
			}
			tag, err := tx.Exec(ctx, `
                INSERT INTO verification_budgets AS b
                    (scope,subject,used,expires_at,cooldown_until,owner)
                VALUES ($1,$2,1,$3,$4,$5)
                ON CONFLICT (scope,subject) DO UPDATE SET
                    used=CASE WHEN b.expires_at <= $6 THEN 1 ELSE b.used+1 END,
                    expires_at=CASE WHEN b.expires_at <= $6 THEN EXCLUDED.expires_at ELSE b.expires_at END,
                    cooldown_until=EXCLUDED.cooldown_until, owner=EXCLUDED.owner
                WHERE (b.cooldown_until IS NULL OR b.cooldown_until <= $6)
                  AND (b.expires_at <= $6 OR b.used < $7)`,
				b.scope, key, b.end, until, owner, now, b.limit)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				if b.scope == "identity" {
					var cooling bool
					if err = tx.QueryRow(ctx, `SELECT COALESCE(cooldown_until > $1,false)
                        FROM verification_budgets WHERE scope='identity' AND subject=$2`, now, key).Scan(&cooling); err != nil {
						return err
					}
					if !cooling {
						return kxerr.ErrVerifyCodeDailyLimit
					}
				}
				return kxerr.ErrVerifyCodeRateLimited
			}
		}
		return nil
	})
}

// Independently purge idle buckets. A midnight rollover must not truncate an
// active 60-second cooldown. Keep maintenance outside the delivery transaction.
func (s *RedisSessionStore) purgeVerificationBudgets(ctx context.Context) error {
	_, err := s.pg.Exec(ctx, `DELETE FROM verification_budgets
        WHERE expires_at<=now() AND (cooldown_until IS NULL OR cooldown_until<=now())`)
	return err
}

// RunBudgetCleanup expires counters even on an idle server.
func (s *RedisSessionStore) RunBudgetCleanup(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	for {
		purgeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := s.purgeVerificationBudgets(purgeCtx)
		cancel()
		if err != nil && ctx.Err() == nil {
			kxlog.Warn("verification budget cleanup failed")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Failed deliveries retain IP and global usage. A delayed cleanup cannot refund
// a newer reservation for the same address, even across a day boundary.
func (s *RedisSessionStore) refundVerification(ctx context.Context, identity, token string) error {
	_, err := s.pg.Exec(ctx, `UPDATE verification_budgets SET used=used-1, owner=NULL, cooldown_until=NULL
        WHERE scope='identity' AND subject=$1 AND owner=$2 AND used>0`,
		budgetDigest("identity", strings.ToLower(identity)), budgetDigest("owner", token))
	return err
}
