package media

import (
	"math/rand/v2"
	"os"
	"testing"
	"time"

	kxerr "github.com/kerynex/kerynex-proto/errors"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestMediaBudgets(t *testing.T) {
	addr := os.Getenv("KERYNEX_TEST_REDIS")
	if addr == "" {
		t.Skip("set KERYNEX_TEST_REDIS to an isolated Redis address")
	}
	db := redis.NewClient(&redis.Options{Addr: addr, DB: 12})
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	s := Service{sessions: NewSessionStore(db)}
	ctx := t.Context()
	uid := rand.Int32N(1 << 30) //nolint:gosec // Isolate test counters only.
	for range 10 {
		require.NoError(t, s.budget(ctx, uid, "upload", maxFileSize))
	}
	require.ErrorIs(t, s.budget(ctx, uid, "upload", maxFileSize), kxerr.ErrMediaRateLimited)
	for range 120 {
		require.NoError(t, s.budget(ctx, uid, "sign", 0))
	}
	require.ErrorIs(t, s.budget(ctx, uid, "sign", 0), kxerr.ErrMediaRateLimited)
	require.NoError(t, s.budget(ctx, uid+1, "sign", 0))
	require.Equal(t, 5*time.Minute, downloadURLTTL)
}
