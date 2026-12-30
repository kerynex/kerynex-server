package sync

import (
	"context"
	"errors"
	"fmt"
	"github.com/kerynex/kerynex-server/internal/session"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-x/kxlog"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

// DeviceInfo holds the device data needed for push routing.
type DeviceInfo struct {
	DeviceID     string
	SessionID    string
	UserID       int32
	PushToken    string
	PushPlatform sharedv1.PushPlatform
	IsOnline     bool
}

// DeviceRepo queries device sessions and online status for push routing.
type DeviceRepo struct {
	pool *pgxpool.Pool
	rdb  redis.UniversalClient
}

// NewDeviceRepo creates a new device repository for push routing.
func NewDeviceRepo(pool *pgxpool.Pool, rdb redis.UniversalClient) *DeviceRepo {
	return &DeviceRepo{pool: pool, rdb: rdb}
}

// ListDevicesWithStatus returns all devices for a user with their
// online status. Online status is determined by the presence of
// conn:{user_id}:{session_id}:{device_id} keys in Redis.
func (r *DeviceRepo) ListDevicesWithStatus(ctx context.Context, userID int32) ([]DeviceInfo, error) {
	q := `SELECT device_id,session_id, push_token, push_platform FROM device_sessions WHERE user_id = $1`
	rows, err := r.pool.Query(ctx, q, userID)
	if err != nil {
		return nil, fmt.Errorf("list devices: %w", err)
	}
	defer rows.Close()

	var devices []DeviceInfo
	for rows.Next() {
		d := DeviceInfo{UserID: userID}
		var platform int16
		if err := rows.Scan(&d.DeviceID, &d.SessionID, &d.PushToken, &platform); err != nil {
			return nil, err
		}
		d.PushPlatform = sharedv1.PushPlatform(platform)
		devices = append(devices, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Check online status for all devices via Redis pipeline.
	if len(devices) > 0 {
		pipe := r.rdb.Pipeline()
		cmds := make([]*redis.IntCmd, len(devices))
		for i, d := range devices {
			connKey := session.OnlineKey(userID, d.DeviceID, d.SessionID)
			cmds[i] = pipe.Exists(ctx, connKey)
		}
		_, _ = pipe.Exec(ctx)
		for i, cmd := range cmds {
			if cmd.Err() == nil {
				devices[i].IsOnline = cmd.Val() > 0
			}
		}
		kxlog.Debug("device repo: online status check",
			zap.Int32("user_id", userID),
			zap.Int("device_count", len(devices)),
		)
	}

	return devices, nil
}

// IsConversationMuted reports whether the user disabled visible alerts for a
// conversation. Missing per-user state is treated as not muted so delivery can
// still trigger a client sync.
func (r *DeviceRepo) IsConversationMuted(ctx context.Context, userID int32, conversationID int64) (bool, error) {
	var muted bool
	err := r.pool.QueryRow(ctx, `
		SELECT is_muted
		FROM user_conversations
		WHERE user_id = $1 AND conversation_id = $2`,
		userID, conversationID,
	).Scan(&muted)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("get conversation mute state: %w", err)
	}
	return muted, nil
}
