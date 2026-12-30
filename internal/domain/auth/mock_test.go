package auth

import (
	"context"
	"github.com/kerynex/kerynex-server/internal/domain/user"
	"github.com/kerynex/kerynex-server/internal/middleware"
	"time"

	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/model"
)

// ── mockUserRepo ──

type mockUserRepo struct {
	findByPhoneFn    func(context.Context, string) (*model.User, error)
	findByEmailFn    func(context.Context, string) (*model.User, error)
	findByIDFn       func(context.Context, int32) (*model.User, error)
	findByUsernameFn func(context.Context, string) (*model.User, error)
	findByIDsFn      func(context.Context, []int32) ([]*model.User, error)
	createFn         func(context.Context, *model.User) (int32, error)

	updateProfileFn func(context.Context, int32, *string, *string, *string) error
	setUsernameFn   func(context.Context, int32, string) error
}

func (m *mockUserRepo) FindByPhone(ctx context.Context, v string) (*model.User, error) {
	return m.findByPhoneFn(ctx, v)
}
func (m *mockUserRepo) FindByEmail(ctx context.Context, v string) (*model.User, error) {
	return m.findByEmailFn(ctx, v)
}
func (m *mockUserRepo) FindByID(ctx context.Context, id int32) (*model.User, error) {
	return m.findByIDFn(ctx, id)
}
func (m *mockUserRepo) FindByUsername(ctx context.Context, v string) (*model.User, error) {
	return m.findByUsernameFn(ctx, v)
}
func (m *mockUserRepo) FindByIDs(ctx context.Context, ids []int32) ([]*model.User, error) {
	return m.findByIDsFn(ctx, ids)
}
func (m *mockUserRepo) FindByIDsFiltered(_ context.Context, _ int32, ids []int32) ([]*model.User, error) {
	return m.findByIDsFn(context.Background(), ids)
}
func (m *mockUserRepo) Create(ctx context.Context, u *model.User) (int32, error) {
	return m.createFn(ctx, u)
}
func (m *mockUserRepo) UpdateProfile(ctx context.Context, uid int32, n, s, a *string) error {
	return m.updateProfileFn(ctx, uid, n, s, a)
}
func (m *mockUserRepo) SetUsername(ctx context.Context, uid int32, u string) error {
	return m.setUsernameFn(ctx, uid, u)
}

// ── mockDeviceRepo ──

type mockDeviceRepo struct {
	upsertFn              func(context.Context, *model.DeviceSession) error
	evictAndUpsertTxFn    func(context.Context, *model.DeviceSession) ([]*model.DeviceSession, error)
	changeFn              func(middleware.Identity, user.SessionChange) ([]*model.DeviceSession, error)
	rotateTokensFn        func(context.Context, int32, string, string, string, string) (bool, error)
	findByUserAndDeviceFn func(context.Context, int32, string) (*model.DeviceSession, error)
	listByUserFn          func(context.Context, int32) ([]*model.DeviceSession, error)
}

func (m *mockDeviceRepo) EvictAndUpsertTx(ctx context.Context, d *model.DeviceSession, _ string) ([]*model.DeviceSession, error) {
	if m.evictAndUpsertTxFn != nil {
		return m.evictAndUpsertTxFn(ctx, d)
	}
	return nil, m.upsertFn(ctx, d)
}
func (m *mockDeviceRepo) ApplySessionChange(_ context.Context, actor middleware.Identity, change user.SessionChange) ([]*model.DeviceSession, error) {
	return m.changeFn(actor, change)
}
func (m *mockDeviceRepo) RotateTokens(ctx context.Context, uid int32, did, old, refresh, access string) (bool, error) {
	return m.rotateTokensFn(ctx, uid, did, old, refresh, access)
}
func (m *mockDeviceRepo) FindByUserAndDevice(ctx context.Context, uid int32, did string) (*model.DeviceSession, error) {
	return m.findByUserAndDeviceFn(ctx, uid, did)
}
func (m *mockDeviceRepo) ListByUser(ctx context.Context, uid int32) ([]*model.DeviceSession, error) {
	return m.listByUserFn(ctx, uid)
}
func (m *mockDeviceRepo) UpdatePushToken(context.Context, int32, string, string, string, sharedv1.PushPlatform) error {
	panic("unexpected push")
}
func (m *mockDeviceRepo) ClearPushToken(context.Context, int32, string, string) error {
	panic("unexpected push")
}

// ── mockTokenStore ──

type mockSessionStore struct {
	createSessionFn   func(context.Context, string, sessionData, time.Duration) error
	createRefreshFn   func(context.Context, string, int32, string, time.Duration) error
	validateRefreshFn func(context.Context, string) (int32, string, error)
	deleteSessionFn   func(context.Context, string) error
	deleteRefreshFn   func(context.Context, string) error

	checkLoginLockedFn         func(context.Context, string, string) (bool, error)
	incrLoginFailureFn         func(context.Context, string, string) error
	clearLoginFailureFn        func(context.Context, string, string) error
	checkRefreshRateLimitFn    func(context.Context, int32) error
	createVerifySessionFn      func(context.Context, string, string, string) (string, error)
	validateVerifyCodeFn       func(context.Context, string, string) (string, string, error)
	deleteVerifySessionFn      func(context.Context, string, string)
	createResetVerifySessionFn func(context.Context, string, string, string, int32) (string, error)
	validateResetVerifyCodeFn  func(context.Context, string, string) (int32, error)
	deleteResetVerifySessionFn func(context.Context, string, string)
	createResetTokenFn         func(context.Context, int32) (string, error)
	validateResetTokenFn       func(context.Context, string) (int32, error)
}

func (m *mockSessionStore) CreateSession(ctx context.Context, h string, d sessionData, ttl time.Duration) error {
	return m.createSessionFn(ctx, h, d, ttl)
}
func (m *mockSessionStore) CreateRefresh(ctx context.Context, h string, uid int32, did string, ttl time.Duration) error {
	return m.createRefreshFn(ctx, h, uid, did, ttl)
}
func (m *mockSessionStore) ValidateRefresh(ctx context.Context, token string) (int32, string, error) {
	return m.validateRefreshFn(ctx, token)
}
func (m *mockSessionStore) DeleteSession(ctx context.Context, h string) error {
	return m.deleteSessionFn(ctx, h)
}
func (m *mockSessionStore) DeleteRefresh(ctx context.Context, h string) error {
	return m.deleteRefreshFn(ctx, h)
}
func (m *mockSessionStore) CheckLoginLocked(ctx context.Context, t, v string) (bool, error) {
	return m.checkLoginLockedFn(ctx, t, v)
}
func (m *mockSessionStore) IncrLoginFailure(ctx context.Context, t, v string) error {
	return m.incrLoginFailureFn(ctx, t, v)
}
func (m *mockSessionStore) ClearLoginFailure(ctx context.Context, t, v string) error {
	return m.clearLoginFailureFn(ctx, t, v)
}
func (m *mockSessionStore) CheckRefreshRateLimit(ctx context.Context, userID int32) error {
	if m.checkRefreshRateLimitFn != nil {
		return m.checkRefreshRateLimitFn(ctx, userID)
	}
	return nil
}
func (m *mockSessionStore) CreateVerifySession(ctx context.Context, code, id, idType string) (string, error) {
	return m.createVerifySessionFn(ctx, code, id, idType)
}
func (m *mockSessionStore) ValidateVerifyCode(ctx context.Context, token, code string) (string, string, error) {
	return m.validateVerifyCodeFn(ctx, token, code)
}
func (m *mockSessionStore) DeleteVerifySession(ctx context.Context, token, id string) {
	if m.deleteVerifySessionFn != nil {
		m.deleteVerifySessionFn(ctx, token, id)
	}
}
func (m *mockSessionStore) CreateResetVerifySession(ctx context.Context, code, id, idType string, uid int32) (string, error) {
	return m.createResetVerifySessionFn(ctx, code, id, idType, uid)
}
func (m *mockSessionStore) ValidateResetVerifyCode(ctx context.Context, token, code string) (int32, error) {
	return m.validateResetVerifyCodeFn(ctx, token, code)
}
func (m *mockSessionStore) DeleteResetVerifySession(ctx context.Context, token, id string) {
	if m.deleteResetVerifySessionFn != nil {
		m.deleteResetVerifySessionFn(ctx, token, id)
	}
}
func (m *mockSessionStore) CreateResetToken(ctx context.Context, uid int32) (string, error) {
	return m.createResetTokenFn(ctx, uid)
}
func (m *mockSessionStore) ValidateResetToken(ctx context.Context, token string) (int32, error) {
	return m.validateResetTokenFn(ctx, token)
}

// ── mockCodeSender ──

type mockCodeSender struct {
	sendSMSFn   func(context.Context, string, string) error
	sendEmailFn func(context.Context, string, string) error
}

func (m *mockCodeSender) SendSMS(ctx context.Context, phone, code string) error {
	if m.sendSMSFn != nil {
		return m.sendSMSFn(ctx, phone, code)
	}
	return nil
}
func (m *mockCodeSender) SendEmail(ctx context.Context, email, code string) error {
	if m.sendEmailFn != nil {
		return m.sendEmailFn(ctx, email, code)
	}
	return nil
}
