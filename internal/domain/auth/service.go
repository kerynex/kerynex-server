package auth

import (
	"context"
	"errors"
	"fmt"
	"github.com/kerynex/kerynex-x/kxlog"
	"time"

	"github.com/google/uuid"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/domain/user"
	"github.com/kerynex/kerynex-server/internal/infra"
	"github.com/kerynex/kerynex-server/internal/middleware"
	"github.com/kerynex/kerynex-server/internal/model"
	"go.uber.org/zap"
)

// Service implements auth business logic.
type Service struct {
	users           user.Repository
	devices         user.DeviceRepository
	sessions        SessionStore
	codeSender      CodeSender
	pub             *infra.Publisher
	bcryptCost      int
	accessTokenTTL  time.Duration
	refreshTokenTTL time.Duration
	devFixedCode    string
}

// ServiceConfig holds parameters for creating a Service.
type ServiceConfig struct {
	BcryptCost      int
	AccessTokenTTL  time.Duration
	RefreshTokenTTL time.Duration
	DevFixedCode    string // non-empty = use this code instead of random (dev only)
}

// NewService creates a new auth service.
func NewService(
	users user.Repository,
	devices user.DeviceRepository,
	sessions SessionStore,
	codeSender CodeSender,
	pub *infra.Publisher,
	cfg ServiceConfig,
) *Service {
	return &Service{
		users:           users,
		devices:         devices,
		sessions:        sessions,
		codeSender:      codeSender,
		pub:             pub,
		bcryptCost:      cfg.BcryptCost,
		accessTokenTTL:  cfg.AccessTokenTTL,
		refreshTokenTTL: cfg.RefreshTokenTTL,
		devFixedCode:    cfg.DevFixedCode,
	}
}

// TokenPair holds a newly issued access + refresh token pair.
type TokenPair struct {
	AccessToken  string
	RefreshToken string
	ExpiresIn    int32 // access token TTL in seconds
	UserID       int32
	DeviceID     string
	IsNewUser    bool
	User         *model.User
}

// stageTokens prepares both cache entries before publishing the device row.
// Neither token is returned to a caller until the database write succeeds.
func (s *Service) stageTokens(ctx context.Context, userID int32, deviceID, sessionID string) (*TokenPair, error) {
	access, accessHash, err := GenerateAccessToken()
	if err != nil {
		return nil, err
	}
	refresh, refreshHash, err := GenerateRefreshToken()
	if err != nil {
		return nil, err
	}
	pair := &TokenPair{AccessToken: access, RefreshToken: refresh, ExpiresIn: int32(s.accessTokenTTL.Seconds()), UserID: userID, DeviceID: deviceID}
	if err = s.sessions.CreateSession(ctx, accessHash, sessionData{UserID: userID, DeviceID: deviceID, SessionID: sessionID}, s.accessTokenTTL); err != nil {
		return nil, err
	}
	if err = s.sessions.CreateRefresh(ctx, refreshHash, userID, deviceID, s.refreshTokenTTL); err != nil {
		s.discardTokens(ctx, accessHash, refreshHash)
		return nil, err
	}
	return pair, nil
}

func (s *Service) discardTokens(ctx context.Context, access, refresh string) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if refresh != "" {
		if err := s.sessions.DeleteRefresh(cleanup, refresh); err != nil {
			kxlog.Warn("failed to revoke refresh token", zap.Error(err))
		}
	}
	if access != "" {
		if err := s.sessions.DeleteSession(cleanup, access); err != nil {
			kxlog.Warn("failed to revoke access token", zap.Error(err))
		}
	}
}

func (s *Service) loginDevice(ctx context.Context, u *model.User, device *model.DeviceSession) (*TokenPair, error) {
	device.SessionID = uuid.NewString()
	pair, err := s.stageTokens(ctx, u.ID, device.DeviceID, device.SessionID)
	if err != nil {
		return nil, err
	}
	device.UserID = u.ID
	device.RefreshTokenHash = HashToken(pair.RefreshToken)
	device.AccessTokenHash = HashToken(pair.AccessToken)
	replaced, err := s.devices.EvictAndUpsertTx(ctx, device, u.PasswordHash)
	if err != nil {
		s.discardTokens(ctx, device.AccessTokenHash, device.RefreshTokenHash)
		return nil, fmt.Errorf("evict and upsert device: %w", err)
	}
	user.FinishRevocations(ctx, s.sessions, s.pub, replaced)
	pair.User = u
	return pair, nil
}

// LoginByPassword authenticates a user by identity + password.
// Enforces login rate limiting and same-type device
// eviction.
func (s *Service) LoginByPassword(ctx context.Context, identityType apiv1.IdentityType, identityValue, password string, device *model.DeviceSession) (*TokenPair, error) {
	if err := ValidateIdentity(identityType, identityValue); err != nil {
		return nil, err
	}

	idTypeStr := identityType.String()

	// Check login lockout.
	locked, err := s.sessions.CheckLoginLocked(ctx, idTypeStr, identityValue)
	if err != nil {
		return nil, err
	}
	if locked {
		return nil, kxerr.ErrAccountLocked
	}

	u, err := s.findUserByIdentity(ctx, identityType, identityValue)
	if err != nil {
		return nil, err
	}
	if u == nil {
		return nil, kxerr.ErrUserNotFound
	}
	if u.PasswordHash == "" {
		return nil, kxerr.ErrPasswordNotSet
	}
	if err = CheckPassword(u.PasswordHash, password); err != nil {
		if e := s.sessions.IncrLoginFailure(ctx, idTypeStr, identityValue); e != nil {
			kxlog.Warn("failed to increment login failure counter", zap.Error(e))
		}
		return nil, kxerr.ErrInvalidPassword
	}

	if e := s.sessions.ClearLoginFailure(ctx, idTypeStr, identityValue); e != nil {
		kxlog.Warn("failed to clear login failure counter", zap.Error(e))
	}

	return s.loginDevice(ctx, u, device)
}

// RefreshTokens exchanges a refresh token for a new token pair.
// The old refresh token is invalidated (rotation).
//
// If the token is not found in Redis it has either expired or been
// rotated already (possible replay). In both cases the client must
// re-authenticate, so we return a single ErrRefreshInvalid without
// further distinction — we cannot reliably identify the compromised
// device from a missing token alone.
func (s *Service) RefreshTokens(ctx context.Context, oldRefreshToken string) (*TokenPair, error) {
	userID, deviceID, err := s.sessions.ValidateRefresh(ctx, oldRefreshToken)
	if err != nil {
		return nil, kxerr.ErrRefreshInvalid
	}

	if err = s.sessions.CheckRefreshRateLimit(ctx, userID); err != nil {
		return nil, err
	}

	oldHash := HashToken(oldRefreshToken)
	current, err := s.devices.FindByUserAndDevice(ctx, userID, deviceID)
	if err != nil {
		return nil, err
	}
	if current == nil || current.RefreshTokenHash != oldHash || current.SessionID == "" {
		return nil, kxerr.ErrRefreshInvalid
	}
	pair, err := s.stageTokens(ctx, userID, deviceID, current.SessionID)
	if err != nil {
		return nil, err
	}
	access, refresh := HashToken(pair.AccessToken), HashToken(pair.RefreshToken)
	ok, err := s.devices.RotateTokens(ctx, userID, deviceID, oldHash, refresh, access)
	if err != nil || !ok {
		s.discardTokens(ctx, access, refresh)
		if err != nil {
			return nil, err
		}
		return nil, kxerr.ErrRefreshInvalid
	}
	s.discardTokens(ctx, "", oldHash)
	return pair, nil

}

// Logout revokes the current device's access and refresh tokens
// and removes the device session.
func (s *Service) Logout(ctx context.Context, id middleware.Identity) error {
	return s.applyChange(ctx, id, user.SessionChange{Kind: user.RevokeOne, DeviceID: id.DeviceID, SessionID: id.SessionID})
}

// RegisterUser creates a new user account.
func (s *Service) RegisterUser(ctx context.Context, identityType apiv1.IdentityType, identityValue string) (*model.User, error) {
	if err := ValidateIdentity(identityType, identityValue); err != nil {
		return nil, err
	}

	now := time.Now().UnixMilli()
	u := &model.User{
		AccountType: sharedv1.AccountType_ACCOUNT_TYPE_USER,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	switch identityType {
	case apiv1.IdentityType_IDENTITY_TYPE_PHONE:
		u.Phone = identityValue
	case apiv1.IdentityType_IDENTITY_TYPE_EMAIL:
		u.Email = identityValue
	default:
		return nil, fmt.Errorf("unsupported identity type: %d", identityType)
	}

	id, err := s.users.Create(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("create user: %w", err)
	}
	u.ID = id
	return u, nil
}

func (s *Service) findUserByIdentity(ctx context.Context, identityType apiv1.IdentityType, identityValue string) (*model.User, error) {
	switch identityType {
	case apiv1.IdentityType_IDENTITY_TYPE_PHONE:
		return s.users.FindByPhone(ctx, identityValue)
	case apiv1.IdentityType_IDENTITY_TYPE_EMAIL:
		return s.users.FindByEmail(ctx, identityValue)
	default:
		return nil, fmt.Errorf("unsupported identity type: %d", identityType)
	}
}

// RequestVerifyCode generates and sends a verification code.
func (s *Service) RequestVerifyCode(ctx context.Context, identityType apiv1.IdentityType, identityValue string) (string, int32, error) {
	if err := ValidateIdentity(identityType, identityValue); err != nil {
		return "", 0, err
	}

	idTypeStr := identityType.String()
	return s.sendVerifyCode(ctx, identityType, identityValue, func(code string) (string, func(), error) {
		token, err := s.sessions.CreateVerifySession(ctx, code, identityValue, idTypeStr)
		cleanup := func() { s.sessions.DeleteVerifySession(ctx, token, identityValue) }
		return token, cleanup, err
	})
}

// VerifyCode validates a verification code and logs in or registers
// the user.
func (s *Service) VerifyCode(ctx context.Context, verifyToken, code string, device *model.DeviceSession) (*TokenPair, error) {
	identity, idTypeStr, err := s.sessions.ValidateVerifyCode(ctx, verifyToken, code)
	if err != nil {
		return nil, err
	}

	identityType := parseIdentityType(idTypeStr)
	u, err := s.findUserByIdentity(ctx, identityType, identity)
	if err != nil {
		return nil, err
	}

	isNew := false
	if u == nil {
		u, err = s.RegisterUser(ctx, identityType, identity)
		if errors.Is(err, user.ErrIdentityExists) {
			// A concurrent verification already created this identity.
			u, err = s.findUserByIdentity(ctx, identityType, identity)
			if err == nil && u == nil {
				return nil, kxerr.ErrUserNotFound
			}
		} else {
			isNew = err == nil
		}
		if err != nil {
			return nil, err
		}
	}
	pair, err := s.loginDevice(ctx, u, device)
	if err != nil {
		return nil, err
	}
	pair.IsNewUser = isNew
	return pair, nil

}

// LogoutAll revokes all device sessions and tokens for a user.
func (s *Service) LogoutAll(ctx context.Context, id middleware.Identity) error {
	return s.applyChange(ctx, id, user.SessionChange{Kind: user.RevokeAll})
}

// SetupPassword sets a password for a passwordless account.
func (s *Service) SetupPassword(ctx context.Context, id middleware.Identity, newPassword string) error {
	userID := id.UserID
	u, err := s.users.FindByID(ctx, userID)
	if err != nil {
		return err
	}
	if u == nil {
		return kxerr.ErrUserNotFound
	}
	if u.PasswordHash != "" {
		return kxerr.ErrPasswordAlreadySet
	}

	if err = ValidatePasswordStrength(newPassword); err != nil {
		return kxerr.ErrPasswordTooWeak
	}

	hash, err := HashPassword(newPassword, s.bcryptCost)
	if err != nil {
		return err
	}
	return s.applyChange(ctx, id, user.SessionChange{Kind: user.SetPassword, PasswordHash: hash})
}

// ChangePassword changes the user's password and revokes all other
// device sessions.
func (s *Service) ChangePassword(ctx context.Context, id middleware.Identity, oldPassword, newPassword string) error {
	userID := id.UserID
	u, err := s.users.FindByID(ctx, userID)
	if err != nil {
		return err
	}
	if u == nil {
		return kxerr.ErrUserNotFound
	}
	if u.PasswordHash == "" {
		return kxerr.ErrPasswordNotSet
	}

	if err = CheckPassword(u.PasswordHash, oldPassword); err != nil {
		return kxerr.ErrInvalidPassword
	}

	if err = ValidatePasswordStrength(newPassword); err != nil {
		return kxerr.ErrPasswordTooWeak
	}

	if CheckPassword(u.PasswordHash, newPassword) == nil {
		return kxerr.ErrSamePassword
	}

	hash, err := HashPassword(newPassword, s.bcryptCost)
	if err != nil {
		return err
	}
	return s.applyChange(ctx, id, user.SessionChange{Kind: user.ChangePassword, PreviousHash: u.PasswordHash, PasswordHash: hash})
}

// ResetPasswordRequest initiates a password reset flow step 1).
func (s *Service) ResetPasswordRequest(ctx context.Context, identityType apiv1.IdentityType, identityValue string) (string, int32, error) {
	if err := ValidateIdentity(identityType, identityValue); err != nil {
		return "", 0, err
	}

	u, err := s.findUserByIdentity(ctx, identityType, identityValue)
	if err != nil {
		return "", 0, err
	}
	if u == nil {
		return "", 0, kxerr.ErrUserNotFound
	}

	idTypeStr := identityType.String()
	return s.sendVerifyCode(ctx, identityType, identityValue, func(code string) (string, func(), error) {
		token, err := s.sessions.CreateResetVerifySession(ctx, code, identityValue, idTypeStr, u.ID)
		cleanup := func() { s.sessions.DeleteResetVerifySession(ctx, token, identityValue) }
		return token, cleanup, err
	})
}

// ResetPasswordVerify validates the reset verification code and
// returns a one-time reset token step 2).
func (s *Service) ResetPasswordVerify(ctx context.Context, verifyToken, code string) (resetToken string, expiresIn int32, err error) {
	userID, err := s.sessions.ValidateResetVerifyCode(ctx, verifyToken, code)
	if err != nil {
		return "", 0, err
	}

	token, err := s.sessions.CreateResetToken(ctx, userID)
	if err != nil {
		return "", 0, err
	}

	return token, int32(resetTokenTTL.Seconds()), nil
}

// ResetPasswordConfirm sets a new password using a reset token and
// revokes all device sessions step 3).
func (s *Service) ResetPasswordConfirm(ctx context.Context, resetToken, newPassword string) error {
	userID, err := s.sessions.ValidateResetToken(ctx, resetToken)
	if err != nil {
		return err
	}

	if err = ValidatePasswordStrength(newPassword); err != nil {
		return kxerr.ErrPasswordTooWeak
	}

	hash, err := HashPassword(newPassword, s.bcryptCost)
	if err != nil {
		return err
	}
	return s.applyChange(ctx, middleware.Identity{UserID: userID}, user.SessionChange{Kind: user.ResetPassword, PasswordHash: hash})
}

func (s *Service) applyChange(ctx context.Context, actor middleware.Identity, change user.SessionChange) error {
	removed, err := s.devices.ApplySessionChange(ctx, actor, change)
	if err != nil {
		return err
	}
	user.FinishRevocations(ctx, s.sessions, s.pub, removed)
	return nil
}

// sendVerifyCode creates a session and reserves its budget before delivery.
// A sender failure retires only the session returned by createSession.
func (s *Service) sendVerifyCode(
	ctx context.Context,
	identityType apiv1.IdentityType,
	identityValue string,
	createSession func(code string) (token string, cleanup func(), err error),
) (string, int32, error) {
	code, err := GenerateVerifyCode()
	if err != nil {
		return "", 0, err
	}
	if s.devFixedCode != "" {
		code = s.devFixedCode
	}

	token, cleanup, err := createSession(code)
	if err != nil {
		return "", 0, err
	}

	if err = s.sendCode(ctx, identityType, identityValue, code); err != nil {
		cleanup()
		return "", 0, kxerr.ErrVerifyCodeSendFailed
	}

	return token, int32(verifySessionTTL.Seconds()), nil
}

// sendCode dispatches the verification code via the appropriate channel.
func (s *Service) sendCode(ctx context.Context, identityType apiv1.IdentityType, identityValue, code string) error {
	switch identityType {
	case apiv1.IdentityType_IDENTITY_TYPE_PHONE:
		return s.codeSender.SendSMS(ctx, identityValue, code)
	case apiv1.IdentityType_IDENTITY_TYPE_EMAIL:
		return s.codeSender.SendEmail(ctx, identityValue, code)
	default:
		return fmt.Errorf("unsupported identity type for code sending: %d", identityType)
	}
}

// parseIdentityType converts a protobuf enum string back to IdentityType.
func parseIdentityType(s string) apiv1.IdentityType {
	if v, ok := apiv1.IdentityType_value[s]; ok {
		return apiv1.IdentityType(v)
	}
	return apiv1.IdentityType_IDENTITY_TYPE_UNSPECIFIED
}
