package gateway

import (
	"context"
	"time"

	"github.com/kerynex/kerynex-server/internal/middleware"
	"github.com/kerynex/kerynex-server/internal/session"
	"github.com/redis/go-redis/v9"
)

type SessionLookup interface {
	Lookup(context.Context, string) (middleware.Identity, error)
}

func (c *Conn) onlineKey() string {
	return session.OnlineKey(c.userID, c.deviceID, c.sessionID)
}

func (c *Conn) authorized(ctx context.Context) bool {
	if c.isAgent {
		return true
	}
	id, err := c.session.Lookup(ctx, c.tokenHash)
	return err == nil && id.UserID == c.userID && id.DeviceID == c.deviceID && id.SessionID != "" && id.SessionID == c.sessionID
}

func (c *Conn) matchesKick(sid string) bool {
	if c.isAgent {
		return sid == ""
	}
	return sid != "" && sid == c.sessionID
}

// Old sockets must never renew or delete a newer connection's lease.
var renew = redis.NewScript(`if redis.call('GET',KEYS[1]) == ARGV[1] then
 return redis.call('PEXPIRE',KEYS[1],ARGV[2])
end
return 0`)
var release = redis.NewScript(`if redis.call('GET',KEYS[1]) == ARGV[1] then
 return redis.call('DEL',KEYS[1])
end
return 0`)

func (c *Conn) renewLease(ctx context.Context) bool {
	n, err := renew.Run(ctx, c.rdb, []string{c.onlineKey()}, c.owner, heartbeatTTL.Milliseconds()).Int()
	if err == nil && n == 1 && !c.isAgent {
		_ = c.rdb.Set(ctx, session.LastSeenKey(c.userID), time.Now().UnixMilli(), 7*24*time.Hour).Err()
	}
	return err == nil && n == 1
}
func (c *Conn) releaseLease(ctx context.Context) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_ = release.Run(cleanup, c.rdb, []string{c.onlineKey()}, c.owner).Err()
}
