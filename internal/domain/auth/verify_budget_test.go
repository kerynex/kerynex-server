package auth

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	"github.com/kerynex/kerynex-server/db/postgres"
	"github.com/kerynex/kerynex-server/internal/middleware"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func budgetPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("KERYNEX_REACTION_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	ctx := t.Context()
	admin, err := pgxpool.New(ctx, dsn)
	require.NoError(t, err)
	db := "verify_" + uuid.NewString()
	identifier := pgx.Identifier{db}.Sanitize()
	_, err = admin.Exec(ctx, "CREATE DATABASE "+identifier)
	require.NoError(t, err)
	t.Cleanup(func() {
		defer admin.Close()
		_, err := admin.Exec(context.Background(), "DROP DATABASE "+identifier)
		require.NoError(t, err)
	})
	cfg := admin.Config()
	cfg.ConnConfig.Database = db
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	v, err := postgres.Migrate(ctx, pool)
	require.NoError(t, err)
	require.Equal(t, int64(1), v)
	return pool
}

func budgetCache(t *testing.T) *redis.Client {
	t.Helper()
	addr := os.Getenv("KERYNEX_TEST_REDIS")
	if addr == "" {
		t.Skip("requires isolated Redis")
	}
	r := redis.NewClient(&redis.Options{Addr: addr, DB: 12})
	t.Cleanup(func() { require.NoError(t, r.Close()) })
	return r
}

func usage(t *testing.T, pg *pgxpool.Pool, scope, subject string) int {
	t.Helper()
	var n int
	require.NoError(t, pg.QueryRow(t.Context(), "SELECT coalesce(sum(used),0) FROM verification_budgets WHERE scope=$1 AND subject=$2", scope, budgetDigest(scope, subject)).Scan(&n))
	return n
}

func TestVerificationBudgetWindows(t *testing.T) {
	pg := budgetPool(t)
	s := NewSessionStore(budgetCache(t), pg)
	ip := "192.0.2.3"
	id := uuid.NewString() + "@example.org"
	ctx := middleware.WithClientIP(t.Context(), ip)
	exec := func(sql string) { _, err := pg.Exec(ctx, sql); require.NoError(t, err) }
	code, err := GenerateVerifyCode()
	require.NoError(t, err)
	token, err := s.CreateVerifySession(ctx, code, strings.ToUpper(id), "email")
	require.NoError(t, err)
	_, err = s.CreateResetVerifySession(ctx, code, id, "email", 1)
	require.ErrorIs(t, err, kxerr.ErrVerifyCodeRateLimited)
	require.Equal(t, 1, usage(t, pg, "global", ""))
	require.Equal(t, 1, usage(t, pg, "ip", ip))
	exec("UPDATE verification_budgets SET expires_at=now()-interval '1 second' WHERE scope!='ip'")
	require.NoError(t, s.purgeVerificationBudgets(ctx))
	_, err = s.CreateVerifySession(ctx, code, id, "email")
	require.ErrorIs(t, err, kxerr.ErrVerifyCodeRateLimited)
	exec("UPDATE verification_budgets SET cooldown_until=now()-interval '1 second' WHERE scope='identity'")
	next, err := s.CreateResetVerifySession(ctx, code, id, "email", 1)
	require.NoError(t, err)
	s.DeleteVerifySession(ctx, token, id)
	require.Equal(t, 1, usage(t, pg, "identity", id))
	require.Equal(t, 1, usage(t, pg, "global", ""))
	require.Equal(t, 2, usage(t, pg, "ip", ip))
	s.DeleteResetVerifySession(ctx, next, id)
	require.Equal(t, 0, usage(t, pg, "identity", id))
	require.Equal(t, 2, usage(t, pg, "ip", ip))
	exec("UPDATE verification_budgets SET used=10 WHERE scope='identity'")
	_, err = s.CreateVerifySession(ctx, code, id, "email")
	require.ErrorIs(t, err, kxerr.ErrVerifyCodeDailyLimit)
	require.Equal(t, 1, usage(t, pg, "global", ""))
	exec("UPDATE verification_budgets SET expires_at=now()-interval '1 second',cooldown_until=NULL")
	require.NoError(t, s.purgeVerificationBudgets(ctx))
	var left int
	require.NoError(t, pg.QueryRow(ctx, "SELECT count(*) FROM verification_budgets").Scan(&left))
	require.Zero(t, left)
}

func TestConcurrentBudgetBoundaries(t *testing.T) {
	pg := budgetPool(t)
	r := budgetCache(t)
	s := NewSessionStore(r, pg)
	race := func(perIP bool, want int32) {
		var wg sync.WaitGroup
		var success atomic.Int32
		failures := make(chan error, 48)
		for i := range cap(failures) {
			wg.Go(func() {
				ip := "192.0.2.8"
				if !perIP {
					ip = fmt.Sprintf("192.0.2.%d", i+20)
				}
				ctx := middleware.WithClientIP(t.Context(), ip)
				err := s.reserveVerification(ctx, uuid.NewString()+"@example.org", uuid.NewString())
				if err == nil {
					success.Add(1)
				} else if !errors.Is(err, kxerr.ErrVerifyCodeRateLimited) {
					failures <- err
				}
			})
		}
		wg.Wait()
		close(failures)
		for err := range failures {
			require.NoError(t, err)
		}
		require.Equal(t, want, success.Load())
	}
	race(true, verifyIPLimit)
	require.Equal(t, 20, usage(t, pg, "global", ""))
	require.Equal(t, 20, usage(t, pg, "ip", "192.0.2.8"))
	_, err := pg.Exec(t.Context(), "UPDATE verification_budgets SET used=998 WHERE scope='global'")
	require.NoError(t, err)
	race(false, 2)
	require.Equal(t, 1000, usage(t, pg, "global", ""))
	var n int
	require.NoError(t, pg.QueryRow(t.Context(), "SELECT count(*) FROM verification_budgets WHERE scope='identity'").Scan(&n))
	require.Equal(t, 22, n)
}

func TestVerificationBudgetFailure(t *testing.T) {
	r := budgetCache(t)
	pg := budgetPool(t)
	s := NewSessionStore(r, pg)
	ctx := middleware.WithClientIP(t.Context(), "192.0.2.77")
	id := uuid.NewString() + "@example.org"
	var deliveries int
	sender := &mockCodeSender{sendEmailFn: func(context.Context, string, string) error {
		deliveries++
		return errors.New("delivery unavailable")
	}}
	service := &Service{sessions: s, codeSender: sender}
	request := func() error {
		_, _, err := service.RequestVerifyCode(ctx, apiv1.IdentityType_IDENTITY_TYPE_EMAIL, id)
		return err
	}
	for range 2 {
		require.ErrorIs(t, request(), kxerr.ErrVerifyCodeSendFailed)
	}
	require.Equal(t, 2, deliveries)
	require.Equal(t, 2, usage(t, pg, "global", ""))
	require.Equal(t, 2, usage(t, pg, "ip", "192.0.2.77"))
	require.Equal(t, 0, usage(t, pg, "identity", id))
	_, err := pg.Exec(ctx, "DROP TABLE verification_budgets")
	require.NoError(t, err)
	require.Error(t, request())
	require.Equal(t, 2, deliveries)
}

func TestVerificationMailboxSyntax(t *testing.T) {
	for _, id := range []string{"User <member@example.org>", "member@example.org (comment)", " member@example.org"} {
		require.ErrorIs(t, validateEmail(id), kxerr.ErrInvalidEmail)
	}
	require.NoError(t, validateEmail("Member+list@example.org"))
}
