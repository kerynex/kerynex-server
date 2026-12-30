package push

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/domain/user"
)

// Service implements push token management business logic.
type Service struct {
	devices user.DeviceRepository
}

// NewService creates a new push service.
func NewService(devices user.DeviceRepository) *Service {
	return &Service{devices: devices}
}

func (s *Service) RegisterToken(ctx context.Context, userID int32, deviceID, sessionID, token string, platform sharedv1.PushPlatform) error {
	err := s.devices.UpdatePushToken(ctx, userID, deviceID, sessionID, token, platform)
	if errors.Is(err, pgx.ErrNoRows) {
		return kxerr.ErrDeviceNotFound
	}
	return err
}

func (s *Service) UnregisterToken(ctx context.Context, userID int32, deviceID, sessionID string) error {
	err := s.devices.ClearPushToken(ctx, userID, deviceID, sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return kxerr.ErrPushTokenNotFound
	}
	return err
}
