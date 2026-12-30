package model

import (
	"time"

	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
)

// DeviceSession represents a row in the device_sessions table.
type DeviceSession struct {
	SessionID        string                `db:"session_id"`
	ID               int64                 `db:"id"`
	UserID           int32                 `db:"user_id"`
	DeviceID         string                `db:"device_id"`
	DeviceType       sharedv1.DeviceType   `db:"device_type"`
	DeviceName       string                `db:"device_name"`
	DeviceModel      string                `db:"device_model"`
	OSVersion        string                `db:"os_version"`
	AppVersion       string                `db:"app_version"`
	PushToken        string                `db:"push_token"`
	PushPlatform     sharedv1.PushPlatform `db:"push_platform"`
	LoginIP          string                `db:"login_ip"`
	RefreshTokenHash string                `db:"refresh_token_hash"`
	AccessTokenHash  string                `db:"access_token_hash"`
	LoginAt          int64                 `db:"login_at"`       // Unix ms
	LastActiveAt     int64                 `db:"last_active_at"` // Unix ms
}

// ToProto converts a DeviceSession to the api proto Device message.
func (d *DeviceSession) ToProto(isCurrent bool) *apiv1.Device {
	return &apiv1.Device{
		DeviceId: d.DeviceID, SessionId: d.SessionID,
		DeviceType:   d.DeviceType,
		DeviceName:   d.DeviceName,
		DeviceModel:  d.DeviceModel,
		OsVersion:    d.OSVersion,
		AppVersion:   d.AppVersion,
		LoginIp:      d.LoginIP,
		LoginAt:      d.LoginAt,
		LastActiveAt: d.LastActiveAt,
		IsCurrent:    isCurrent,
	}
}

// DeviceSessionFromInput converts a proto DeviceInput to a DeviceSession.
// Returns nil if the input is nil.
func DeviceSessionFromInput(d *apiv1.DeviceInput) *DeviceSession {
	if d == nil {
		return nil
	}
	now := time.Now().UnixMilli()
	ds := &DeviceSession{
		DeviceID:     d.DeviceId,
		DeviceType:   d.DeviceType,
		DeviceName:   d.DeviceName,
		DeviceModel:  d.DeviceModel,
		OSVersion:    d.OsVersion,
		AppVersion:   d.AppVersion,
		LoginAt:      now,
		LastActiveAt: now,
	}
	if d.PushToken != nil {
		ds.PushToken = d.PushToken.Token
		ds.PushPlatform = d.PushToken.Platform
	}
	return ds
}
