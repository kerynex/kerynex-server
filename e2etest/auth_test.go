//go:build e2e

package e2etest

import (
	"context"
	"crypto/rand"
	"testing"

	"connectrpc.com/connect"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAuth_VerifyCodeFlow(t *testing.T) {
	ctx := context.Background()
	phone := RandomPhone()

	reqResp, err := env.Auth.RequestVerifyCode(ctx, connect.NewRequest(&apiv1.RequestVerifyCodeRequest{
		IdentityType:  apiv1.IdentityType_IDENTITY_TYPE_PHONE,
		IdentityValue: phone,
	}))
	require.NoError(t, err)
	assert.NotEmpty(t, reqResp.Msg.VerifyToken)
	assert.Positive(t, reqResp.Msg.ExpiresIn)

	verifyResp, err := env.Auth.VerifyCode(ctx, connect.NewRequest(&apiv1.VerifyCodeRequest{
		VerifyToken: reqResp.Msg.VerifyToken,
		Code:        testVerifyCode,
		DeviceInfo: &apiv1.DeviceInput{
			DeviceId: "e2e-auth", DeviceType: sharedv1.DeviceType_DEVICE_TYPE_CLI,
			DeviceName: "E2E", DeviceModel: "Test", OsVersion: "Linux", AppVersion: "0.0.1",
		},
	}))
	require.NoError(t, err)
	assert.Positive(t, verifyResp.Msg.UserId)
	assert.NotEmpty(t, verifyResp.Msg.AccessToken)
	assert.NotEmpty(t, verifyResp.Msg.RefreshToken)
	assert.True(t, verifyResp.Msg.IsNewUser)
}

func TestAuth_RefreshToken(t *testing.T) {
	ctx := context.Background()
	phone := RandomPhone()

	reqResp, err := env.Auth.RequestVerifyCode(ctx, connect.NewRequest(&apiv1.RequestVerifyCodeRequest{
		IdentityType: apiv1.IdentityType_IDENTITY_TYPE_PHONE, IdentityValue: phone,
	}))
	require.NoError(t, err)

	verifyResp, err := env.Auth.VerifyCode(ctx, connect.NewRequest(&apiv1.VerifyCodeRequest{
		VerifyToken: reqResp.Msg.VerifyToken, Code: testVerifyCode,
		DeviceInfo: &apiv1.DeviceInput{
			DeviceId: "e2e-refresh", DeviceType: sharedv1.DeviceType_DEVICE_TYPE_CLI,
			DeviceName: "E2E", DeviceModel: "Test", OsVersion: "Linux", AppVersion: "0.0.1",
		},
	}))
	require.NoError(t, err)

	refreshResp, err := env.Auth.RefreshToken(ctx, connect.NewRequest(&apiv1.RefreshTokenRequest{
		RefreshToken: verifyResp.Msg.RefreshToken,
	}))
	require.NoError(t, err)
	assert.NotEmpty(t, refreshResp.Msg.AccessToken)
	assert.NotEmpty(t, refreshResp.Msg.RefreshToken)
}

func TestAuth_PasswordFlow(t *testing.T) {
	ctx := context.Background()
	phone := RandomPhone()

	// Register user manually to keep the phone.
	reqResp, err := env.Auth.RequestVerifyCode(ctx, connect.NewRequest(&apiv1.RequestVerifyCodeRequest{
		IdentityType: apiv1.IdentityType_IDENTITY_TYPE_PHONE, IdentityValue: phone,
	}))
	require.NoError(t, err)
	verifyResp, err := env.Auth.VerifyCode(ctx, connect.NewRequest(&apiv1.VerifyCodeRequest{
		VerifyToken: reqResp.Msg.VerifyToken, Code: testVerifyCode,
		DeviceInfo: &apiv1.DeviceInput{
			DeviceId: "e2e-pw", DeviceType: sharedv1.DeviceType_DEVICE_TYPE_CLI,
			DeviceName: "E2E", DeviceModel: "Test", OsVersion: "Linux", AppVersion: "0.0.1",
		},
	}))
	require.NoError(t, err)
	token := verifyResp.Msg.AccessToken

	// Setup password.
	_, err = env.Auth.SetupPassword(ctx, WithAuth(token, &apiv1.SetupPasswordRequest{
		NewPassword: "E2eTest@1234",
	}))
	require.NoError(t, err)

	// Login with password (different device type to avoid eviction).
	loginResp, err := env.Auth.LoginPassword(ctx, connect.NewRequest(&apiv1.LoginPasswordRequest{
		IdentityType:  apiv1.IdentityType_IDENTITY_TYPE_PHONE,
		IdentityValue: phone,
		Password:      "E2eTest@1234",
		DeviceInfo: &apiv1.DeviceInput{
			DeviceId: "e2e-pw-login", DeviceType: sharedv1.DeviceType_DEVICE_TYPE_WEB,
			DeviceName: "E2E", DeviceModel: "Test", OsVersion: "Linux", AppVersion: "0.0.1",
		},
	}))
	require.NoError(t, err)
	assert.NotEmpty(t, loginResp.Msg.AccessToken)

	// Change password.
	_, err = env.Auth.ChangePassword(ctx, WithAuth(token, &apiv1.ChangePasswordRequest{
		OldPassword: "E2eTest@1234",
		NewPassword: "E2eNew@5678",
	}))
	require.NoError(t, err)
}

func TestAuth_Logout(t *testing.T) {
	ctx := context.Background()
	_, token := env.RegisterUser(t)

	_, err := env.Auth.Logout(ctx, WithAuth(token, &apiv1.LogoutRequest{}))
	require.NoError(t, err)

	// Token should be invalid after logout.
	_, err = env.User.GetProfile(ctx, WithAuth(token, &apiv1.GetProfileRequest{}))
	assert.Error(t, err)
}

func TestAuth_GetClientConfig(t *testing.T) {
	ctx := context.Background()

	resp, err := env.Auth.GetClientConfig(ctx, connect.NewRequest(&apiv1.GetClientConfigRequest{}))
	require.NoError(t, err)
	assert.NotEmpty(t, resp.Msg.Gateway.WsUrl)
}

func TestAuth_ResetPasswordFlow(t *testing.T) {
	ctx := context.Background()
	phone := RandomPhone()

	// Register and set password.
	reqResp, err := env.Auth.RequestVerifyCode(ctx, connect.NewRequest(&apiv1.RequestVerifyCodeRequest{
		IdentityType: apiv1.IdentityType_IDENTITY_TYPE_PHONE, IdentityValue: phone,
	}))
	require.NoError(t, err)
	verifyResp, err := env.Auth.VerifyCode(ctx, connect.NewRequest(&apiv1.VerifyCodeRequest{
		VerifyToken: reqResp.Msg.VerifyToken, Code: testVerifyCode,
		DeviceInfo: &apiv1.DeviceInput{
			DeviceId: "e2e-reset", DeviceType: sharedv1.DeviceType_DEVICE_TYPE_CLI,
			DeviceName: "E2E", DeviceModel: "Test", OsVersion: "Linux", AppVersion: "0.0.1",
		},
	}))
	require.NoError(t, err)
	token := verifyResp.Msg.AccessToken
	_, err = env.Auth.SetupPassword(ctx, WithAuth(token, &apiv1.SetupPasswordRequest{NewPassword: "OldPass@1234"}))
	require.NoError(t, err)

	// ResetPasswordRequest uses a separate verify session (resetVerifyPrefix),
	// so it does not conflict with the registration cooldown.
	resetReqResp, err := env.Auth.ResetPasswordRequest(ctx, connect.NewRequest(&apiv1.ResetPasswordRequestRequest{
		IdentityType: apiv1.IdentityType_IDENTITY_TYPE_PHONE, IdentityValue: phone,
	}))
	require.NoError(t, err)
	assert.NotEmpty(t, resetReqResp.Msg.VerifyToken)

	resetVerifyResp, err := env.Auth.ResetPasswordVerify(ctx, connect.NewRequest(&apiv1.ResetPasswordVerifyRequest{
		VerifyToken: resetReqResp.Msg.VerifyToken, Code: testVerifyCode,
	}))
	require.NoError(t, err)
	assert.NotEmpty(t, resetVerifyResp.Msg.ResetToken)

	_, err = env.Auth.ResetPasswordConfirm(ctx, connect.NewRequest(&apiv1.ResetPasswordConfirmRequest{
		ResetToken: resetVerifyResp.Msg.ResetToken, NewPassword: "NewReset@5678",
	}))
	require.NoError(t, err)
}

// ══════════════════════════════════════════════════════════════════
// Missing RPC tests
// ══════════════════════════════════════════════════════════════════

func TestAuth_LogoutAll(t *testing.T) {
	ctx := context.Background()
	phone := RandomPhone()

	// Register and setup password.
	userReqResp, err := env.Auth.RequestVerifyCode(ctx, connect.NewRequest(&apiv1.RequestVerifyCodeRequest{
		IdentityType: apiv1.IdentityType_IDENTITY_TYPE_PHONE, IdentityValue: phone,
	}))
	require.NoError(t, err)
	verifyResp, err := env.Auth.VerifyCode(ctx, connect.NewRequest(&apiv1.VerifyCodeRequest{
		VerifyToken: userReqResp.Msg.VerifyToken, Code: testVerifyCode,
		DeviceInfo: &apiv1.DeviceInput{
			DeviceId: "e2e-la-1", DeviceType: sharedv1.DeviceType_DEVICE_TYPE_CLI,
			DeviceName: "E2E", DeviceModel: "Test", OsVersion: "Linux", AppVersion: "0.0.1",
		},
	}))
	require.NoError(t, err)
	token1 := verifyResp.Msg.AccessToken

	password := rand.Text() + "Aa1"
	_, err = env.Auth.SetupPassword(ctx, WithAuth(token1, &apiv1.SetupPasswordRequest{NewPassword: password}))
	require.NoError(t, err)

	// Login on second device.
	loginResp, err := env.Auth.LoginPassword(ctx, connect.NewRequest(&apiv1.LoginPasswordRequest{
		IdentityType: apiv1.IdentityType_IDENTITY_TYPE_PHONE, IdentityValue: phone, Password: password,
		DeviceInfo: &apiv1.DeviceInput{
			DeviceId: "e2e-la-2", DeviceType: sharedv1.DeviceType_DEVICE_TYPE_WEB,
			DeviceName: "E2E-2", DeviceModel: "Test", OsVersion: "Linux", AppVersion: "0.0.1",
		},
	}))
	require.NoError(t, err)
	token2 := loginResp.Msg.AccessToken

	// LogoutAll from device 1.
	_, err = env.Auth.LogoutAll(ctx, WithAuth(token1, &apiv1.LogoutAllRequest{}))
	require.NoError(t, err)

	// Both tokens should be invalid.
	_, err = env.User.GetProfile(ctx, WithAuth(token1, &apiv1.GetProfileRequest{}))
	require.Error(t, err)

	_, err = env.User.GetProfile(ctx, WithAuth(token2, &apiv1.GetProfileRequest{}))
	require.Error(t, err)
}

// ══════════════════════════════════════════════════════════════════
// Error scenario tests
// ══════════════════════════════════════════════════════════════════

func TestAuth_Error_InvalidVerifyCode(t *testing.T) {
	ctx := context.Background()
	phone := RandomPhone()

	reqResp, err := env.Auth.RequestVerifyCode(ctx, connect.NewRequest(&apiv1.RequestVerifyCodeRequest{
		IdentityType: apiv1.IdentityType_IDENTITY_TYPE_PHONE, IdentityValue: phone,
	}))
	require.NoError(t, err)

	// Wrong code → should fail.
	wrongCode := string('0'+(testVerifyCode[0]-'0'+1)%10) + testVerifyCode[1:]
	_, err = env.Auth.VerifyCode(ctx, connect.NewRequest(&apiv1.VerifyCodeRequest{
		VerifyToken: reqResp.Msg.VerifyToken, Code: wrongCode,
		DeviceInfo: &apiv1.DeviceInput{
			DeviceId: "e2e-err", DeviceType: sharedv1.DeviceType_DEVICE_TYPE_CLI,
			DeviceName: "E2E", DeviceModel: "Test", OsVersion: "Linux", AppVersion: "0.0.1",
		},
	}))
	require.Error(t, err)
}

func TestAuth_Error_InvalidPassword(t *testing.T) {
	ctx := context.Background()
	phone := RandomPhone()

	// Register and setup password.
	reqResp, err := env.Auth.RequestVerifyCode(ctx, connect.NewRequest(&apiv1.RequestVerifyCodeRequest{
		IdentityType: apiv1.IdentityType_IDENTITY_TYPE_PHONE, IdentityValue: phone,
	}))
	require.NoError(t, err)
	verifyResp, err := env.Auth.VerifyCode(ctx, connect.NewRequest(&apiv1.VerifyCodeRequest{
		VerifyToken: reqResp.Msg.VerifyToken, Code: testVerifyCode,
		DeviceInfo: &apiv1.DeviceInput{
			DeviceId: "e2e-pw", DeviceType: sharedv1.DeviceType_DEVICE_TYPE_CLI,
			DeviceName: "E2E", DeviceModel: "Test", OsVersion: "Linux", AppVersion: "0.0.1",
		},
	}))
	require.NoError(t, err)

	_, err = env.Auth.SetupPassword(ctx, WithAuth(verifyResp.Msg.AccessToken, &apiv1.SetupPasswordRequest{
		NewPassword: "E2eValid@1234",
	}))
	require.NoError(t, err)

	// Login with wrong password → should fail.
	_, err = env.Auth.LoginPassword(ctx, connect.NewRequest(&apiv1.LoginPasswordRequest{
		IdentityType: apiv1.IdentityType_IDENTITY_TYPE_PHONE, IdentityValue: phone, Password: "WrongPass@1234",
		DeviceInfo: &apiv1.DeviceInput{
			DeviceId: "e2e-pw2", DeviceType: sharedv1.DeviceType_DEVICE_TYPE_CLI,
			DeviceName: "E2E", DeviceModel: "Test", OsVersion: "Linux", AppVersion: "0.0.1",
		},
	}))
	require.Error(t, err)
}

func TestAuth_Error_PasswordAlreadySet(t *testing.T) {
	ctx := context.Background()
	phone := RandomPhone()

	reqResp, err := env.Auth.RequestVerifyCode(ctx, connect.NewRequest(&apiv1.RequestVerifyCodeRequest{
		IdentityType: apiv1.IdentityType_IDENTITY_TYPE_PHONE, IdentityValue: phone,
	}))
	require.NoError(t, err)
	verifyResp, err := env.Auth.VerifyCode(ctx, connect.NewRequest(&apiv1.VerifyCodeRequest{
		VerifyToken: reqResp.Msg.VerifyToken, Code: testVerifyCode,
		DeviceInfo: &apiv1.DeviceInput{
			DeviceId: "e2e-pas", DeviceType: sharedv1.DeviceType_DEVICE_TYPE_CLI,
			DeviceName: "E2E", DeviceModel: "Test", OsVersion: "Linux", AppVersion: "0.0.1",
		},
	}))
	require.NoError(t, err)
	token := verifyResp.Msg.AccessToken

	_, err = env.Auth.SetupPassword(ctx, WithAuth(token, &apiv1.SetupPasswordRequest{NewPassword: "E2eFirst@1234"}))
	require.NoError(t, err)

	// Setup again → should fail with PASSWORD_ALREADY_SET.
	_, err = env.Auth.SetupPassword(ctx, WithAuth(token, &apiv1.SetupPasswordRequest{NewPassword: "E2eSecond@1234"}))
	require.Error(t, err)
}

func TestAuth_Error_SamePassword(t *testing.T) {
	ctx := context.Background()
	phone := RandomPhone()

	reqResp, err := env.Auth.RequestVerifyCode(ctx, connect.NewRequest(&apiv1.RequestVerifyCodeRequest{
		IdentityType: apiv1.IdentityType_IDENTITY_TYPE_PHONE, IdentityValue: phone,
	}))
	require.NoError(t, err)
	verifyResp, err := env.Auth.VerifyCode(ctx, connect.NewRequest(&apiv1.VerifyCodeRequest{
		VerifyToken: reqResp.Msg.VerifyToken, Code: testVerifyCode,
		DeviceInfo: &apiv1.DeviceInput{
			DeviceId: "e2e-same", DeviceType: sharedv1.DeviceType_DEVICE_TYPE_CLI,
			DeviceName: "E2E", DeviceModel: "Test", OsVersion: "Linux", AppVersion: "0.0.1",
		},
	}))
	require.NoError(t, err)
	token := verifyResp.Msg.AccessToken

	_, err = env.Auth.SetupPassword(ctx, WithAuth(token, &apiv1.SetupPasswordRequest{NewPassword: "E2eSame@1234"}))
	require.NoError(t, err)

	// Change to same password → should fail with SAME_PASSWORD.
	_, err = env.Auth.ChangePassword(ctx, WithAuth(token, &apiv1.ChangePasswordRequest{
		OldPassword: "E2eSame@1234", NewPassword: "E2eSame@1234",
	}))
	require.Error(t, err)
}

func TestAuth_Error_InvalidToken(t *testing.T) {
	ctx := context.Background()

	// Use a completely fake token.
	_, err := env.User.GetProfile(ctx, WithAuth("kxs_fake_invalid_token_12345", &apiv1.GetProfileRequest{}))
	require.Error(t, err)
}

// Exercise concurrent first logins, new password sessions and token rotation
// against the same unique device-session indexes.
func TestAuth_ConcurrentRegistration(t *testing.T) {
	for range 12 {
		t.Run("account", func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			phone := RandomPhone()
			uid, access := env.RegisterUserWithDevice(t, phone, "registration")
			password := rand.Text() + "Aa1"
			_, err := env.Auth.SetupPassword(ctx, WithAuth(access, &apiv1.SetupPasswordRequest{NewPassword: password}))
			require.NoError(t, err)
			login, err := env.Auth.LoginPassword(ctx, connect.NewRequest(&apiv1.LoginPasswordRequest{
				IdentityType: apiv1.IdentityType_IDENTITY_TYPE_PHONE, IdentityValue: phone, Password: password,
				DeviceInfo: &apiv1.DeviceInput{DeviceId: "browser", DeviceType: sharedv1.DeviceType_DEVICE_TYPE_WEB, DeviceName: "Browser", AppVersion: "0.0.1"},
			}))
			require.NoError(t, err)
			require.Equal(t, uid, login.Msg.UserId)
			refresh := &apiv1.RefreshTokenRequest{RefreshToken: login.Msg.RefreshToken}
			pair, err := env.Auth.RefreshToken(ctx, connect.NewRequest(refresh))
			require.NoError(t, err)
			_, err = env.User.GetProfile(ctx, WithAuth(pair.Msg.AccessToken, &apiv1.GetProfileRequest{}))
			require.NoError(t, err)
			_, err = env.Auth.RefreshToken(ctx, connect.NewRequest(refresh))
			require.Error(t, err)
		})
	}
}

func TestAuth_ConcurrentSameTypeLogin(t *testing.T) {
	ctx := t.Context()
	phone := RandomPhone()
	_, access := env.RegisterUserWithDevice(t, phone, "first")
	password := rand.Text() + "Aa1"
	_, err := env.Auth.SetupPassword(ctx, WithAuth(access, &apiv1.SetupPasswordRequest{NewPassword: password}))
	require.NoError(t, err)
	tokens := make([]string, 4)
	if !t.Run("logins", func(t *testing.T) {
		for i := range tokens {
			t.Run("web", func(t *testing.T) {
				t.Parallel()
				resp, loginErr := env.Auth.LoginPassword(ctx, connect.NewRequest(&apiv1.LoginPasswordRequest{
					IdentityType: apiv1.IdentityType_IDENTITY_TYPE_PHONE, IdentityValue: phone, Password: password,
					DeviceInfo: &apiv1.DeviceInput{DeviceId: rand.Text(), DeviceType: sharedv1.DeviceType_DEVICE_TYPE_WEB, DeviceName: "Browser", AppVersion: "0.0.1"},
				}))
				require.NoError(t, loginErr)
				tokens[i] = resp.Msg.AccessToken
			})
		}
	}) {
		return
	}
	valid := 0
	for _, token := range tokens {
		_, err = env.User.GetProfile(ctx, WithAuth(token, &apiv1.GetProfileRequest{}))
		if err == nil {
			valid++
		} else {
			require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
		}
	}
	require.Equal(t, 1, valid)
}
