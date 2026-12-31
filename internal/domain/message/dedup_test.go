package message

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestSendReservation(t *testing.T) {
	addr := os.Getenv("KERYNEX_TEST_REDIS")
	if addr == "" {
		t.Skip("set KERYNEX_TEST_REDIS to an isolated Redis address")
	}
	db := redis.NewClient(&redis.Options{Addr: addr, DB: 11})
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	repo := Repository{rdb: db}
	ctx := t.Context()
	conv := time.Now().UnixNano()
	first, err := repo.claimSend(ctx, 42, conv, 1)
	require.NoError(t, err)
	require.Zero(t, first.messageID)
	// A pending request cannot return an unacknowledged message ID.
	short, cancel := context.WithTimeout(ctx, 70*time.Millisecond)
	defer cancel()
	_, err = repo.claimSend(short, 42, conv, 1)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	// Release on failure even if the client is already gone.
	require.NoError(t, repo.finishSend(short, first))
	newer, err := repo.claimSend(ctx, 42, conv, 1)
	require.NoError(t, err)
	require.Zero(t, newer.messageID)
	require.Error(t, repo.finishSend(ctx, first))
	require.Equal(t, newer.owner, db.Get(ctx, newer.key).Val())
	newer.messageID, newer.createdAt, newer.rootID = 101, 123456789, 99
	require.NoError(t, repo.finishSend(short, newer))
	retry, err := repo.claimSend(ctx, 42, conv, 1)
	require.NoError(t, err)
	require.Equal(t, newer.messageID, retry.messageID)
	require.Equal(t, newer.createdAt, retry.createdAt)
	require.Equal(t, newer.rootID, retry.rootID)
	ttl, err := db.TTL(ctx, newer.key).Result()
	require.NoError(t, err)
	require.Positive(t, ttl)
	require.LessOrEqual(t, ttl, 5*time.Minute)
	other, err := repo.claimSend(ctx, 43, conv, 1)
	require.NoError(t, err)
	require.Zero(t, other.messageID)
	require.NotEqual(t, newer.key, other.key)
	require.NoError(t, repo.finishSend(ctx, other))
	require.NoError(t, db.Del(ctx, newer.key).Err())
}
