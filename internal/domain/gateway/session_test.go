package gateway

import (
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestDelayedKicks(t *testing.T) {
	c := Conn{sessionID: "new"}
	for range 2 {
		require.False(t, c.matchesKick("old"))
		require.False(t, c.matchesKick(""))
		require.True(t, c.matchesKick("new"))
	}
	agent := Conn{isAgent: true}
	require.True(t, agent.matchesKick(""))
	require.False(t, agent.matchesKick("new"))
}
func TestConnectionLease(t *testing.T) {
	addr := os.Getenv("KERYNEX_TEST_REDIS")
	if addr == "" {
		t.Skip("requires isolated Redis")
	}
	r := redis.NewClient(&redis.Options{Addr: addr, DB: 12})
	defer func() { require.NoError(t, r.Close()) }()
	ctx := t.Context()
	sid := uuid.NewString()
	old := Conn{userID: 1, deviceID: "device", sessionID: sid, owner: "old", rdb: r}
	next := Conn{userID: 1, deviceID: "device", sessionID: sid, owner: "new", rdb: r}
	require.NoError(t, r.Set(ctx, next.onlineKey(), next.owner, time.Minute).Err())
	require.False(t, old.renewLease(ctx))
	old.releaseLease(ctx)
	require.True(t, next.renewLease(ctx))
	next.releaseLease(ctx)
	require.Zero(t, r.Exists(ctx, next.onlineKey()).Val())
}
