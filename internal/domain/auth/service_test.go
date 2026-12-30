package auth

import (
	"github.com/kerynex/kerynex-server/internal/domain/user"

	"context"
	"errors"
	"testing"
	"time"

	kxerr "github.com/kerynex/kerynex-proto/errors"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/middleware"
	"github.com/kerynex/kerynex-server/internal/model"
)

// ── test helpers ──

func newTestService(t *testing.T) (*Service, *mockUserRepo, *mockDeviceRepo, *mockSessionStore, *mockCodeSender) {
	t.Helper()
	users := &mockUserRepo{}
	devices := &mockDeviceRepo{}
	sessions := &mockSessionStore{}
	sender := &mockCodeSender{}
	svc := NewService(users, devices, sessions, sender, nil, ServiceConfig{
		BcryptCost:      4,
		AccessTokenTTL:  2 * time.Hour,
		RefreshTokenTTL: 30 * 24 * time.Hour,
	})
	return svc, users, devices, sessions, sender
}

func testUser(id int32, phone string) *model.User {
	hash, _ := HashPassword("ValidPass1", 4)
	return &model.User{
		ID:           id,
		Phone:        phone,
		PasswordHash: hash,
		AccountType:  sharedv1.AccountType_ACCOUNT_TYPE_USER,
		CreatedAt:    time.Now().UnixMilli(),
		UpdatedAt:    time.Now().UnixMilli(),
	}
}

func testDevice() *model.DeviceSession {
	return &model.DeviceSession{
		DeviceID:   "dev-1",
		DeviceType: sharedv1.DeviceType_DEVICE_TYPE_IOS,
	}
}

// ── LoginByPassword ──

func TestLoginByPassword_Success(t *testing.T) {
	svc, users, devices, sessions, _ := newTestService(t)
	u := testUser(1, "+12025550100")
	users.findByPhoneFn = func(_ context.Context, _ string) (*model.User, error) { return u, nil }
	sessions.checkLoginLockedFn = func(context.Context, string, string) (bool, error) { return false, nil }
	sessions.clearLoginFailureFn = func(context.Context, string, string) error { return nil }
	sessions.createSessionFn = func(context.Context, string, sessionData, time.Duration) error { return nil }
	sessions.createRefreshFn = func(context.Context, string, int32, string, time.Duration) error { return nil }
	devices.evictAndUpsertTxFn = func(_ context.Context, _ *model.DeviceSession) ([]*model.DeviceSession, error) { return nil, nil }

	pair, err := svc.LoginByPassword(ctx(), apiv1.IdentityType_IDENTITY_TYPE_PHONE, "+12025550100", "ValidPass1", testDevice())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pair.UserID != 1 {
		t.Errorf("expected user_id=1, got %d", pair.UserID)
	}
	if pair.AccessToken == "" || pair.RefreshToken == "" {
		t.Error("tokens should not be empty")
	}
}

func TestLoginByPassword_AccountLocked(t *testing.T) {
	svc, _, _, sessions, _ := newTestService(t)
	sessions.checkLoginLockedFn = func(context.Context, string, string) (bool, error) { return true, nil }

	_, err := svc.LoginByPassword(ctx(), apiv1.IdentityType_IDENTITY_TYPE_PHONE, "+12025550100", "pass", testDevice())
	if !errors.Is(err, kxerr.ErrAccountLocked) {
		t.Errorf("expected ErrAccountLocked, got %v", err)
	}
}

func TestLoginByPassword_UserNotFound(t *testing.T) {
	svc, users, _, sessions, _ := newTestService(t)
	sessions.checkLoginLockedFn = func(context.Context, string, string) (bool, error) { return false, nil }
	users.findByPhoneFn = func(context.Context, string) (*model.User, error) { return nil, nil }

	_, err := svc.LoginByPassword(ctx(), apiv1.IdentityType_IDENTITY_TYPE_PHONE, "+12025550100", "pass", testDevice())
	if !errors.Is(err, kxerr.ErrUserNotFound) {
		t.Errorf("expected ErrUserNotFound, got %v", err)
	}
}

func TestLoginByPassword_WrongPassword(t *testing.T) {
	svc, users, _, sessions, _ := newTestService(t)
	u := testUser(1, "+12025550100")
	users.findByPhoneFn = func(context.Context, string) (*model.User, error) { return u, nil }
	sessions.checkLoginLockedFn = func(context.Context, string, string) (bool, error) { return false, nil }
	sessions.incrLoginFailureFn = func(context.Context, string, string) error { return nil }

	_, err := svc.LoginByPassword(ctx(), apiv1.IdentityType_IDENTITY_TYPE_PHONE, "+12025550100", "WrongPass1", testDevice())
	if !errors.Is(err, kxerr.ErrInvalidPassword) {
		t.Errorf("expected ErrInvalidPassword, got %v", err)
	}
}

func TestLoginByPassword_PasswordNotSet(t *testing.T) {
	svc, users, _, sessions, _ := newTestService(t)
	u := testUser(1, "+12025550100")
	u.PasswordHash = ""
	users.findByPhoneFn = func(context.Context, string) (*model.User, error) { return u, nil }
	sessions.checkLoginLockedFn = func(context.Context, string, string) (bool, error) { return false, nil }

	_, err := svc.LoginByPassword(ctx(), apiv1.IdentityType_IDENTITY_TYPE_PHONE, "+12025550100", "ValidPass1", testDevice())
	if !errors.Is(err, kxerr.ErrPasswordNotSet) {
		t.Errorf("expected ErrPasswordNotSet, got %v", err)
	}
}

func actor() middleware.Identity {
	return middleware.Identity{UserID: 1, DeviceID: "dev-1", SessionID: "login"}
}

func TestSetupPassword_Success(t *testing.T) {
	svc, users, devices, _, _ := newTestService(t)
	u := testUser(1, "+12025550100")
	u.PasswordHash = ""
	users.findByIDFn = func(_ context.Context, id int32) (*model.User, error) { return u, nil }
	devices.changeFn = func(id middleware.Identity, c user.SessionChange) ([]*model.DeviceSession, error) {
		if id != actor() || c.Kind != user.SetPassword || CheckPassword(c.PasswordHash, "NewPass123") != nil {
			t.Fatal("unexpected password setup")
		}
		return nil, nil
	}
	if err := svc.SetupPassword(ctx(), actor(), "NewPass123"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestSetupPassword_AlreadySet(t *testing.T) {
	svc, users, _, _, _ := newTestService(t)
	u := testUser(1, "+12025550100")
	users.findByIDFn = func(context.Context, int32) (*model.User, error) { return u, nil }

	err := svc.SetupPassword(ctx(), actor(), "NewPass123")
	if !errors.Is(err, kxerr.ErrPasswordAlreadySet) {
		t.Errorf("expected ErrPasswordAlreadySet, got %v", err)
	}
}

func TestSetupPassword_TooWeak(t *testing.T) {
	svc, users, _, _, _ := newTestService(t)
	u := testUser(1, "+12025550100")
	u.PasswordHash = ""
	users.findByIDFn = func(context.Context, int32) (*model.User, error) { return u, nil }

	err := svc.SetupPassword(ctx(), actor(), "weak")
	if !errors.Is(err, kxerr.ErrPasswordTooWeak) {
		t.Errorf("expected ErrPasswordTooWeak, got %v", err)
	}
}

// ── ChangePassword ──

func TestChangePassword_Success(t *testing.T) {
	svc, users, devices, _, _ := newTestService(t)
	u := testUser(1, "+12025550100")
	users.findByIDFn = func(context.Context, int32) (*model.User, error) { return u, nil }
	devices.changeFn = func(id middleware.Identity, c user.SessionChange) ([]*model.DeviceSession, error) {
		if id != actor() || c.Kind != user.ChangePassword || c.PreviousHash != u.PasswordHash || CheckPassword(c.PasswordHash, "NewPass123") != nil {
			t.Fatal("unexpected password change")
		}
		return nil, nil
	}
	if err := svc.ChangePassword(ctx(), actor(), "ValidPass1", "NewPass123"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestChangePassword_WrongOldPassword(t *testing.T) {
	svc, users, _, _, _ := newTestService(t)
	u := testUser(1, "+12025550100")
	users.findByIDFn = func(context.Context, int32) (*model.User, error) { return u, nil }

	err := svc.ChangePassword(ctx(), actor(), "WrongPass1", "NewPass123")
	if !errors.Is(err, kxerr.ErrInvalidPassword) {
		t.Errorf("expected ErrInvalidPassword, got %v", err)
	}
}

func TestChangePassword_SamePassword(t *testing.T) {
	svc, users, _, _, _ := newTestService(t)
	u := testUser(1, "+12025550100")
	users.findByIDFn = func(context.Context, int32) (*model.User, error) { return u, nil }

	err := svc.ChangePassword(ctx(), actor(), "ValidPass1", "ValidPass1")
	if !errors.Is(err, kxerr.ErrSamePassword) {
		t.Errorf("expected ErrSamePassword, got %v", err)
	}
}

func TestChangePassword_NoPasswordSet(t *testing.T) {
	svc, users, _, _, _ := newTestService(t)
	u := testUser(1, "+12025550100")
	u.PasswordHash = ""
	users.findByIDFn = func(context.Context, int32) (*model.User, error) { return u, nil }

	err := svc.ChangePassword(ctx(), actor(), "ValidPass1", "NewPass123")
	if !errors.Is(err, kxerr.ErrPasswordNotSet) {
		t.Errorf("expected ErrPasswordNotSet, got %v", err)
	}
}

// ── Logout / LogoutAll ──

func TestLogout_Success(t *testing.T) {
	for _, all := range []bool{false, true} {
		svc, _, devices, sessions, _ := newTestService(t)
		var deleted int
		sessions.deleteSessionFn = func(context.Context, string) error { deleted++; return nil }
		sessions.deleteRefreshFn = func(context.Context, string) error { deleted++; return nil }
		devices.changeFn = func(id middleware.Identity, c user.SessionChange) ([]*model.DeviceSession, error) {
			if id != actor() || (all && c.Kind != user.RevokeAll) || (!all && (c.Kind != user.RevokeOne || c.SessionID != id.SessionID || c.DeviceID != id.DeviceID)) {
				t.Fatal("incorrect logout scope")
			}
			return []*model.DeviceSession{{RefreshTokenHash: "refresh", AccessTokenHash: "access"}}, nil
		}
		logout := svc.Logout
		if all {
			logout = svc.LogoutAll
		}
		if err := logout(ctx(), actor()); err != nil || deleted != 2 {
			t.Fatal("expected both credentials to be revoked")
		}
	}
}

// ── VerifyCode ──

func TestVerifyCode_NewUser(t *testing.T) {
	svc, users, devices, sessions, _ := newTestService(t)
	sessions.validateVerifyCodeFn = func(context.Context, string, string) (string, string, error) {
		return "+12025550100", apiv1.IdentityType_IDENTITY_TYPE_PHONE.String(), nil
	}
	users.findByPhoneFn = func(context.Context, string) (*model.User, error) { return nil, nil }
	users.createFn = func(_ context.Context, u *model.User) (int32, error) { return 1, nil }
	devices.upsertFn = func(context.Context, *model.DeviceSession) error { return nil }
	sessions.createSessionFn = func(context.Context, string, sessionData, time.Duration) error { return nil }
	sessions.createRefreshFn = func(context.Context, string, int32, string, time.Duration) error { return nil }

	pair, err := svc.VerifyCode(ctx(), "vtoken", "123456", testDevice())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !pair.IsNewUser {
		t.Error("expected IsNewUser=true")
	}
}

func TestVerifyCode_ExistingUser(t *testing.T) {
	svc, users, devices, sessions, _ := newTestService(t)
	u := testUser(1, "+12025550100")
	sessions.validateVerifyCodeFn = func(context.Context, string, string) (string, string, error) {
		return "+12025550100", apiv1.IdentityType_IDENTITY_TYPE_PHONE.String(), nil
	}
	users.findByPhoneFn = func(context.Context, string) (*model.User, error) { return u, nil }
	devices.evictAndUpsertTxFn = func(_ context.Context, _ *model.DeviceSession) ([]*model.DeviceSession, error) { return nil, nil }
	sessions.createSessionFn = func(context.Context, string, sessionData, time.Duration) error { return nil }
	sessions.createRefreshFn = func(context.Context, string, int32, string, time.Duration) error { return nil }

	pair, err := svc.VerifyCode(ctx(), "vtoken", "123456", testDevice())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pair.IsNewUser {
		t.Error("expected IsNewUser=false")
	}
}

// ── RefreshTokens ──

func TestRefreshTokens_Success(t *testing.T) {
	svc, _, devices, sessions, _ := newTestService(t)
	sessions.validateRefreshFn = func(_ context.Context, _ string) (int32, string, error) {
		return 1, "dev-1", nil
	}
	sessions.deleteRefreshFn = func(context.Context, string) error { return nil }
	sessions.createSessionFn = func(context.Context, string, sessionData, time.Duration) error { return nil }
	sessions.createRefreshFn = func(context.Context, string, int32, string, time.Duration) error { return nil }

	devices.findByUserAndDeviceFn = func(context.Context, int32, string) (*model.DeviceSession, error) {
		return &model.DeviceSession{SessionID: "login", RefreshTokenHash: HashToken("kxr_oldtoken")}, nil
	}
	devices.rotateTokensFn = func(context.Context, int32, string, string, string, string) (bool, error) { return true, nil }
	pair, err := svc.RefreshTokens(ctx(), "kxr_oldtoken")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pair.AccessToken == "" || pair.RefreshToken == "" {
		t.Error("tokens should not be empty")
	}
	if pair.UserID != 1 || pair.DeviceID != "dev-1" {
		t.Errorf("expected user_id=1 device_id=dev-1, got %d %s", pair.UserID, pair.DeviceID)
	}
}

func TestRefreshTokens_Invalid(t *testing.T) {
	svc, _, _, sessions, _ := newTestService(t)
	sessions.validateRefreshFn = func(context.Context, string) (int32, string, error) {
		return 0, "", kxerr.ErrRefreshInvalid
	}

	_, err := svc.RefreshTokens(ctx(), "kxr_badtoken")
	if !errors.Is(err, kxerr.ErrRefreshInvalid) {
		t.Errorf("expected ErrRefreshInvalid, got %v", err)
	}
}

// ── helpers ──

func ctx() context.Context { return context.Background() }

func TestLoginRollback(t *testing.T) {
	svc, _, devices, sessions, _ := newTestService(t)
	var access, refresh string
	sessions.createSessionFn = func(_ context.Context, h string, _ sessionData, _ time.Duration) error { access = h; return nil }
	sessions.createRefreshFn = func(_ context.Context, h string, _ int32, _ string, _ time.Duration) error { refresh = h; return nil }
	sessions.deleteRefreshFn = func(_ context.Context, h string) error {
		if refresh == "" || refresh != h {
			t.Error("unexpected refresh cleanup")
		}
		refresh = ""
		return nil
	}
	sessions.deleteSessionFn = func(_ context.Context, h string) error {
		if access == "" || access != h {
			t.Error("unexpected access cleanup")
		}
		access = ""
		return nil
	}
	failed := errors.New("write failed")
	devices.evictAndUpsertTxFn = func(_ context.Context, d *model.DeviceSession) ([]*model.DeviceSession, error) {
		if d.AccessTokenHash == "" || d.RefreshTokenHash == "" || d.AccessTokenHash != access || d.RefreshTokenHash != refresh {
			t.Fatal("hashes must be present in the initial write")
		}
		return nil, failed
	}
	pair, err := svc.loginDevice(t.Context(), testUser(1, "+12025550100"), testDevice())
	if pair != nil || !errors.Is(err, failed) || refresh != "" || access != "" {
		t.Error("failed device write left active sessions")
	}
}
