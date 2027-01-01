package user

import (
	"context"
	"errors"
	"fmt"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	"github.com/kerynex/kerynex-server/internal/middleware"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/model"
)

// DeviceRepository defines database operations for device sessions.
type DeviceRepository interface {
	EvictAndUpsertTx(ctx context.Context, d *model.DeviceSession, expectedPassword string) ([]*model.DeviceSession, error)
	ApplySessionChange(ctx context.Context, actor middleware.Identity, change SessionChange) ([]*model.DeviceSession, error)
	RotateTokens(ctx context.Context, userID int32, deviceID, oldRefresh, refresh, access string) (bool, error)
	FindByUserAndDevice(ctx context.Context, userID int32, deviceID string) (*model.DeviceSession, error)
	ListByUser(ctx context.Context, userID int32) ([]*model.DeviceSession, error)
	UpdatePushToken(ctx context.Context, userID int32, deviceID, sessionID, token string, platform sharedv1.PushPlatform) error
	ClearPushToken(ctx context.Context, userID int32, deviceID, sessionID string) error
}

const deviceColumns = `id, user_id, device_id, device_type, device_name,
	device_model, os_version, app_version, push_token,
	push_platform, login_ip,
	refresh_token_hash, access_token_hash, login_at, last_active_at, session_id`

// PGDeviceRepo implements DeviceRepository using PostgreSQL.
type PGDeviceRepo struct {
	pool *pgxpool.Pool
}

var _ DeviceRepository = (*PGDeviceRepo)(nil)

func NewPGDeviceRepo(pool *pgxpool.Pool) *PGDeviceRepo {
	return &PGDeviceRepo{pool: pool}
}

type deviceExecutor interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func upsertDevice(ctx context.Context, db deviceExecutor, d *model.DeviceSession) error {
	_, err := db.Exec(ctx, `
  INSERT INTO device_sessions (
			user_id, device_id, device_type, device_name, device_model,
			os_version, app_version, push_token, push_platform,
			login_ip, refresh_token_hash,
			access_token_hash, login_at, last_active_at, session_id
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
		ON CONFLICT (user_id, device_id) DO UPDATE SET
			session_id = EXCLUDED.session_id, device_type = EXCLUDED.device_type,
			device_name = EXCLUDED.device_name,
			device_model = EXCLUDED.device_model,
			os_version = EXCLUDED.os_version,
			app_version = EXCLUDED.app_version,
			push_token = EXCLUDED.push_token,
			push_platform = EXCLUDED.push_platform,
			login_ip = EXCLUDED.login_ip,
			refresh_token_hash = EXCLUDED.refresh_token_hash,
			access_token_hash = EXCLUDED.access_token_hash,
			login_at = EXCLUDED.login_at,
			last_active_at = EXCLUDED.last_active_at`,
		d.UserID, d.DeviceID, d.DeviceType, d.DeviceName, d.DeviceModel,
		d.OSVersion, d.AppVersion, d.PushToken, d.PushPlatform,
		d.LoginIP, d.RefreshTokenHash,
		d.AccessTokenHash, d.LoginAt, d.LastActiveAt, d.SessionID,
	)
	if err != nil {
		return fmt.Errorf("upsert device session: %w", err)
	}
	return nil
}

// EvictAndUpsertTx serializes logins for one account, even when there are
// no device rows yet. Return every replaced session for cache invalidation.
func (r *PGDeviceRepo) EvictAndUpsertTx(ctx context.Context, d *model.DeviceSession, expectedPassword string) ([]*model.DeviceSession, error) {
	if d.SessionID == "" || d.RefreshTokenHash == "" || d.AccessTokenHash == "" {
		return nil, errors.New("missing device token hashes")
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin login: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var password string
	if err = tx.QueryRow(ctx, "SELECT COALESCE(password_hash,'') FROM users WHERE id=$1 AND NOT retired FOR UPDATE", d.UserID).Scan(&password); err != nil {
		return nil, fmt.Errorf("lock account: %w", err)
	}
	if password != expectedPassword {
		return nil, kxerr.ErrInvalidPassword
	}
	rows, err := tx.Query(ctx, `SELECT user_id,device_id,refresh_token_hash,access_token_hash,session_id
 FROM device_sessions WHERE user_id=$1 AND (device_id=$2 OR (device_type=$3 AND device_type<>0)) FOR UPDATE`,
		d.UserID, d.DeviceID, d.DeviceType)
	if err != nil {
		return nil, fmt.Errorf("lock devices: %w", err)
	}
	old, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*model.DeviceSession, error) {
		var prev model.DeviceSession
		return &prev, row.Scan(&prev.UserID, &prev.DeviceID, &prev.RefreshTokenHash, &prev.AccessTokenHash, &prev.SessionID)
	})
	if err != nil {
		return nil, fmt.Errorf("read devices: %w", err)
	}
	if d.DeviceType != sharedv1.DeviceType_DEVICE_TYPE_UNSPECIFIED {
		if _, err = tx.Exec(ctx, "DELETE FROM device_sessions WHERE user_id=$1 AND device_type=$2 AND device_id<>$3", d.UserID, d.DeviceType, d.DeviceID); err != nil {
			return nil, fmt.Errorf("evict device: %w", err)
		}
	}
	if err = upsertDevice(ctx, tx, d); err != nil {
		return nil, err
	}
	return old, tx.Commit(ctx)
}

type ChangeKind int

const (
	RevokeOne ChangeKind = iota + 1
	RevokeAll
	SetPassword
	ChangePassword
	ResetPassword
	RetireAccount
	VerifiedEmailRetirement
)

// SessionChange is applied under the same account lock as login.
type SessionChange struct {
	Kind                       ChangeKind
	VerifiedEmail              string
	ReceiptHash                []byte
	DeviceID, SessionID        string
	PreviousHash, PasswordHash string
}

func (r *PGDeviceRepo) ApplySessionChange(ctx context.Context, actor middleware.Identity, change SessionChange) ([]*model.DeviceSession, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// A later registration must not be affected by a challenge for an unknown address.
	if change.Kind == VerifiedEmailRetirement && actor.UserID == 0 {
		if _, err = tx.Exec(ctx, "INSERT INTO deletion_receipts(receipt_hash) VALUES ($1)", change.ReceiptHash); err != nil {
			return nil, err
		}
		return nil, tx.Commit(ctx)
	}
	var password string
	if err = tx.QueryRow(ctx, "SELECT COALESCE(password_hash,'') FROM users WHERE id=$1 AND NOT retired FOR UPDATE", actor.UserID).Scan(&password); err != nil {
		return nil, err
	}
	if change.Kind == VerifiedEmailRetirement {
		var matches bool
		if err := tx.QueryRow(ctx, "SELECT COALESCE(email=$2 AND email<>'',false) FROM users WHERE id=$1", actor.UserID, change.VerifiedEmail).Scan(&matches); err != nil {
			return nil, err
		}
		if !matches {
			return nil, kxerr.ErrVerifyCodeInvalid
		}
	} else if change.Kind != ResetPassword {
		var valid bool
		if actor.SessionID == "" || actor.DeviceID == "" {
			return nil, kxerr.ErrInvalidToken
		}
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM device_sessions WHERE user_id=$1 AND device_id=$2 AND session_id=$3)`, actor.UserID, actor.DeviceID, actor.SessionID).Scan(&valid)
		if err != nil {
			return nil, err
		}
		if !valid {
			return nil, kxerr.ErrInvalidToken
		}
	}
	if change.Kind == SetPassword || change.Kind == ChangePassword || change.Kind == ResetPassword {
		if change.PasswordHash == "" {
			return nil, errors.New("missing password hash")
		}
		if change.Kind == SetPassword && password != "" {
			return nil, kxerr.ErrPasswordAlreadySet
		}
		if change.Kind == ChangePassword && (password == "" || password != change.PreviousHash) {
			return nil, kxerr.ErrInvalidPassword
		}
		if _, err = tx.Exec(ctx, `UPDATE users SET password_hash=$1,updated_at=$2 WHERE id=$3`, change.PasswordHash, time.Now().UnixMilli(), actor.UserID); err != nil {
			return nil, err
		}
	}
	var rows pgx.Rows
	const base = "DELETE FROM device_sessions WHERE user_id=$1"
	const result = " RETURNING " + deviceColumns
	switch change.Kind {
	case SetPassword:
		return nil, tx.Commit(ctx)
	case RevokeOne:
		rows, err = tx.Query(ctx, base+" AND device_id=$2 AND session_id=$3"+result, actor.UserID, change.DeviceID, change.SessionID)
	case ChangePassword:
		rows, err = tx.Query(ctx, base+" AND device_id<>$2"+result, actor.UserID, actor.DeviceID)
	case RetireAccount, VerifiedEmailRetirement:
		if err := retire(ctx, tx, actor.UserID); err != nil {
			return nil, err
		}
		if _, err = tx.Exec(ctx, "INSERT INTO deletion_receipts(receipt_hash,user_id) VALUES ($1,$2)", change.ReceiptHash, actor.UserID); err != nil {
			return nil, err
		}
		fallthrough
	case RevokeAll, ResetPassword:
		rows, err = tx.Query(ctx, base+result, actor.UserID)
	default:
		return nil, errors.New("invalid session operation")
	}
	if err != nil {
		return nil, err
	}
	removed, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*model.DeviceSession, error) { return scanDeviceRow(row) })
	if err != nil {
		return nil, err
	}
	if change.Kind == RevokeOne && len(removed) == 0 {
		return nil, kxerr.ErrDeviceNotFound
	}
	return removed, tx.Commit(ctx)
}

// RotateTokens prevents a stale refresh from overwriting a later login.
func (r *PGDeviceRepo) RotateTokens(ctx context.Context, userID int32, deviceID, oldRefresh, refresh, access string) (bool, error) {
	tag, err := r.pool.Exec(ctx, `UPDATE device_sessions SET refresh_token_hash=$4,access_token_hash=$5
 WHERE user_id=$1 AND device_id=$2 AND refresh_token_hash=$3`, userID, deviceID, oldRefresh, refresh, access)
	if err != nil {
		return false, fmt.Errorf("rotate device tokens: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

func (r *PGDeviceRepo) FindByUserAndDevice(ctx context.Context, userID int32, deviceID string) (*model.DeviceSession, error) {
	return r.scanDevice(ctx, `SELECT `+deviceColumns+` FROM device_sessions WHERE user_id = $1 AND device_id = $2`, userID, deviceID)
}

func (r *PGDeviceRepo) ListByUser(ctx context.Context, userID int32) ([]*model.DeviceSession, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+deviceColumns+` FROM device_sessions WHERE user_id = $1`, userID)
	if err != nil {
		return nil, fmt.Errorf("list devices by user: %w", err)
	}
	defer rows.Close()

	var devices []*model.DeviceSession
	for rows.Next() {
		d, err := scanDeviceRow(rows)
		if err != nil {
			return nil, err
		}
		devices = append(devices, d)
	}
	return devices, rows.Err()
}

func (r *PGDeviceRepo) scanDevice(ctx context.Context, query string, args ...any) (*model.DeviceSession, error) {
	d, err := scanDeviceRow(r.pool.QueryRow(ctx, query, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return d, err
}

func scanDeviceRow(row pgx.Row) (*model.DeviceSession, error) {
	var d model.DeviceSession
	err := row.Scan(
		&d.ID, &d.UserID, &d.DeviceID, &d.DeviceType, &d.DeviceName,
		&d.DeviceModel, &d.OSVersion, &d.AppVersion, &d.PushToken,
		&d.PushPlatform, &d.LoginIP,
		&d.RefreshTokenHash, &d.AccessTokenHash, &d.LoginAt, &d.LastActiveAt, &d.SessionID,
	)
	if err != nil {
		return nil, fmt.Errorf("scan device: %w", err)
	}
	return &d, nil
}

func (r *PGDeviceRepo) UpdatePushToken(ctx context.Context, userID int32, deviceID, sessionID, token string, platform sharedv1.PushPlatform) error {
	tag, err := r.pool.Exec(ctx, `
		UPDATE device_sessions
		SET push_token = $1, push_platform = $2
		WHERE user_id = $3 AND device_id = $4 AND session_id = $5`,
		token, platform, userID, deviceID, sessionID,
	)
	if err != nil {
		return fmt.Errorf("update push token: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

func (r *PGDeviceRepo) ClearPushToken(ctx context.Context, userID int32, deviceID, sessionID string) error {
	tag, err := r.pool.Exec(ctx, `
		UPDATE device_sessions
		SET push_token = '', push_platform = 0
		WHERE user_id = $1 AND device_id = $2 AND session_id = $3 AND push_token <> ''`,
		userID, deviceID, sessionID,
	)
	if err != nil {
		return fmt.Errorf("clear push token: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

// ClearPushTokenIfMatches clears an invalid push identifier only when it is
// still the value stored for the device. A delayed FCM response must not erase
// a newer FID registered by the client in the meantime.
func (r *PGDeviceRepo) ClearPushTokenIfMatches(ctx context.Context, userID int32, deviceID, token string) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE device_sessions
		SET push_token = '', push_platform = 0
		WHERE user_id = $1 AND device_id = $2 AND push_token = $3`,
		userID, deviceID, token,
	)
	if err != nil {
		return fmt.Errorf("clear matching push token: %w", err)
	}
	return nil
}
