package user

import (
	"context"
	"fmt"
	"github.com/kerynex/kerynex-server/internal/middleware"
	"github.com/kerynex/kerynex-x/kxlog"
	"time"

	kxerr "github.com/kerynex/kerynex-proto/errors"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/infra"
	"github.com/kerynex/kerynex-server/internal/model"
	natsv1 "github.com/kerynex/kerynex-server/pkg/proto/interservice/nats/v1"
	"go.uber.org/zap"
)

// SessionRevoker abstracts the token revocation operations needed by
// the user module. Implemented by auth.RedisSessionStore.
type SessionRevoker interface {
	DeleteSession(ctx context.Context, tokenHash string) error
	DeleteRefresh(ctx context.Context, tokenHash string) error
}

// Service implements user business logic.
type Service struct {
	users    Repository
	devices  DeviceRepository
	sessions SessionRevoker
	pub      *infra.Publisher
	bg       *infra.BackgroundGroup
}

// NewService creates a new user service.
func NewService(users Repository, devices DeviceRepository, sessions SessionRevoker, pub *infra.Publisher, bg *infra.BackgroundGroup) *Service {
	return &Service{users: users, devices: devices, sessions: sessions, pub: pub, bg: bg}
}

func (s *Service) GetProfile(ctx context.Context, userID int32) (*model.User, error) {
	u, err := s.users.FindByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if u == nil {
		return nil, kxerr.ErrUserNotFound
	}
	return u, nil
}

func (s *Service) UpdateProfile(ctx context.Context, userID int32, nickname, signature, avatarURL *string) (*model.User, error) {
	if err := s.users.UpdateProfile(ctx, userID, nickname, signature, avatarURL); err != nil {
		return nil, err
	}
	// Publish UserProfileUpdatedEvent to self (multi-device sync).
	s.bg.Go(func(ctx context.Context) {
		s.fanOutProfileUpdate(ctx, userID, nickname, avatarURL, signature)
	})
	return s.GetProfile(ctx, userID)
}

func (s *Service) ListDevices(ctx context.Context, userID int32) ([]*model.DeviceSession, error) {
	return s.devices.ListByUser(ctx, userID)
}

func (s *Service) RemoveDevice(ctx context.Context, actor middleware.Identity, deviceID, sessionID string) error {
	if deviceID == actor.DeviceID {
		return kxerr.ErrCannotRemoveCurrentDev
	}
	removed, err := s.devices.ApplySessionChange(ctx, actor, SessionChange{Kind: RevokeOne, DeviceID: deviceID, SessionID: sessionID})
	if err != nil {
		return err
	}
	FinishRevocations(ctx, s.sessions, s.pub, removed)
	return nil
}

func (s *Service) SetUsername(ctx context.Context, userID int32, username string) (*model.User, error) {
	if IsReservedUsername(username) {
		return nil, kxerr.ErrUsernameReserved
	}

	u, err := s.users.FindByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if u == nil {
		return nil, kxerr.ErrUserNotFound
	}
	if u.UsernameChangedAt != 0 {
		return nil, kxerr.ErrUsernameAlreadyChanged
	}

	if err = s.users.SetUsername(ctx, userID, username); err != nil {
		return nil, err
	}
	// Publish UsernameChangedEvent to self and all contacts.
	s.bg.Go(func(ctx context.Context) {
		s.fanOutUsernameChange(ctx, userID, username)
	})
	return s.GetProfile(ctx, userID)
}

func (s *Service) ResolveUsername(ctx context.Context, username string) (*model.User, error) {
	u, err := s.users.FindByUsername(ctx, username)
	if err != nil {
		return nil, err
	}
	if u == nil {
		return nil, kxerr.ErrUserNotFound
	}
	return u, nil
}

func (s *Service) BatchGetUserInfo(ctx context.Context, callerUserID int32, ids []int32) ([]*model.User, error) {
	users, err := s.users.FindByIDsFiltered(ctx, callerUserID, ids)
	if err != nil {
		return nil, fmt.Errorf("batch get user info: %w", err)
	}
	return users, nil
}

func (s *Service) fanOutProfileUpdate(ctx context.Context, userID int32, nickname, avatarURL, signature *string) {
	evt := &sharedv1.UserProfileUpdatedEvent{UserId: userID}
	if nickname != nil {
		evt.NewNickname = nickname
	}
	if avatarURL != nil {
		evt.NewAvatarUrl = avatarURL
	}
	if signature != nil {
		evt.NewSignature = signature
	}
	// Push to self only (multi-device sync). Contacts fetch fresh
	// profile data on demand when viewing the contact detail page.
	update := &natsv1.UpdateEvent{
		UserId: userID,
		Update: &sharedv1.SnUpdate{Update: &sharedv1.SnUpdate_UserProfileUpdated{UserProfileUpdated: evt}},
	}
	if err := s.pub.PublishUpdate(ctx, userID, update); err != nil {
		kxlog.Warn("publish UserProfileUpdatedEvent", zap.Error(err))
	}
}

func (s *Service) fanOutUsernameChange(ctx context.Context, userID int32, username string) {
	// Push to self only (multi-device sync).
	update := &natsv1.UpdateEvent{
		UserId: userID,
		Update: &sharedv1.SnUpdate{Update: &sharedv1.SnUpdate_UsernameChanged{
			UsernameChanged: &sharedv1.UsernameChangedEvent{UserId: userID, NewUsername: username},
		}},
	}
	if err := s.pub.PublishUpdate(ctx, userID, update); err != nil {
		kxlog.Warn("publish UsernameChangedEvent", zap.Error(err))
	}
}

// FinishRevocations only touches credentials and connections returned by a
// committed transaction. The database has already invalidated every old token.
func FinishRevocations(ctx context.Context, sessions SessionRevoker, pub *infra.Publisher, removed []*model.DeviceSession) {
	if len(removed) == 0 {
		return
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	for _, d := range removed {
		if pub != nil {
			event := &natsv1.OnlinePushEvent{UserId: d.UserID, DeviceId: d.DeviceID, Payload: &natsv1.OnlinePushEvent_Kick{Kick: &natsv1.OnlinePushEvent_KickPayload{SessionId: d.SessionID}}}
			if err := pub.PublishOnlinePush(cleanup, d.UserID, d.DeviceID, event); err != nil {
				kxlog.Warn("publish kick event", zap.Error(err))
			}
		}
		if d.RefreshTokenHash != "" {
			if err := sessions.DeleteRefresh(cleanup, d.RefreshTokenHash); err != nil {
				kxlog.Warn("delete revoked refresh token", zap.Error(err))
			}
		}
		if d.AccessTokenHash != "" {
			if err := sessions.DeleteSession(cleanup, d.AccessTokenHash); err != nil {
				kxlog.Warn("delete revoked access token", zap.Error(err))
			}
		}
	}
}

// BatchGetUserInfoProto returns UserInfo protos for a batch of user IDs.
// Satisfies conversation.UserInfoLookup.
func (s *Service) BatchGetUserInfoProto(ctx context.Context, ids []int32) ([]*sharedv1.UserInfo, error) {
	users, err := s.users.FindByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	infos := make([]*sharedv1.UserInfo, 0, len(users))
	for _, u := range users {
		infos = append(infos, u.ToUserInfo())
	}
	return infos, nil
}
