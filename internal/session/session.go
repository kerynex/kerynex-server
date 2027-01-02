// Package session checks user logins shared by the API and gateway.
package session

import (
	"context"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5/pgxpool"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	"github.com/kerynex/kerynex-server/internal/middleware"
	"github.com/redis/go-redis/v9"
)

type Store struct {
	Redis redis.UniversalClient
	DB    *pgxpool.Pool
}

func Key(hash string) string { return "session:" + hash }

func LastSeenKey(uid int32) string { return fmt.Sprintf("last-seen:%d", uid) }

// OnlineKey isolates presence across successive logins on the same device.
func OnlineKey(uid int32, deviceID, sessionID string) string {
	return fmt.Sprintf("conn:%d:%s:%s", uid, sessionID, deviceID)
}

// Lookup requires both a live access token and the login that issued it.
// Rotation keeps the login stable until it is replaced or revoked.
func (s Store) Lookup(ctx context.Context, hash string) (middleware.Identity, error) {
	vals, err := s.Redis.HGetAll(ctx, Key(hash)).Result()
	if err != nil {
		return middleware.Identity{}, fmt.Errorf("read access session: %w", err)
	}
	uid, err := strconv.ParseInt(vals["user_id"], 10, 32)
	if err != nil || uid <= 0 || vals["device_id"] == "" || vals["session_id"] == "" {
		return middleware.Identity{}, kxerr.ErrInvalidToken
	}
	id := middleware.Identity{UserID: int32(uid), DeviceID: vals["device_id"], SessionID: vals["session_id"], TokenType: middleware.TokenTypeUser}
	var valid bool
	err = s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM device_sessions WHERE user_id=$1 AND device_id=$2 AND session_id=$3)`, id.UserID, id.DeviceID, id.SessionID).Scan(&valid)
	if err != nil {
		return middleware.Identity{}, fmt.Errorf("check login: %w", err)
	}
	if !valid {
		return middleware.Identity{}, kxerr.ErrInvalidToken
	}
	return id, nil
}
