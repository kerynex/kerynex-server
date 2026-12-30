//go:build e2e

package e2etest

import (
	"context"
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUser_GetProfile(t *testing.T) {
	ctx := context.Background()
	userID, token := env.RegisterUser(t)

	resp, err := env.User.GetProfile(ctx, WithAuth(token, &apiv1.GetProfileRequest{}))
	require.NoError(t, err)
	assert.Equal(t, userID, resp.Msg.Profile.UserId)
	assert.NotEmpty(t, resp.Msg.Profile.Username)
	assert.True(t, resp.Msg.Profile.CanChangeUsername)
}

func TestUser_UpdateProfile(t *testing.T) {
	ctx := context.Background()
	_, token := env.RegisterUser(t)

	nick := "E2E Tester"
	sig := "testing"
	resp, err := env.User.UpdateProfile(ctx, WithAuth(token, &apiv1.UpdateProfileRequest{
		Nickname:  &nick,
		Signature: &sig,
	}))
	require.NoError(t, err)
	assert.Equal(t, "E2E Tester", resp.Msg.Profile.Nickname)
	assert.Equal(t, "testing", resp.Msg.Profile.Signature)
}

func TestUser_SetUsername(t *testing.T) {
	ctx := context.Background()
	userID, token := env.RegisterUser(t)

	username := fmt.Sprintf("e2e_user_%d", userID)
	resp, err := env.User.SetUsername(ctx, WithAuth(token, &apiv1.SetUsernameRequest{
		Username: username,
	}))
	require.NoError(t, err)
	assert.Equal(t, username, resp.Msg.Profile.Username)
	assert.False(t, resp.Msg.Profile.CanChangeUsername)
}

func TestUser_ResolveUsername(t *testing.T) {
	ctx := context.Background()
	userID, token := env.RegisterUser(t)

	username := fmt.Sprintf("e2e_resolve_%d", userID)
	_, err := env.User.SetUsername(ctx, WithAuth(token, &apiv1.SetUsernameRequest{Username: username}))
	require.NoError(t, err)

	resp, err := env.User.ResolveUsername(ctx, WithAuth(token, &apiv1.ResolveUsernameRequest{Username: username}))
	require.NoError(t, err)
	assert.Equal(t, userID, resp.Msg.User.UserId)
}

func TestUser_BatchGetUserInfo(t *testing.T) {
	ctx := context.Background()
	userID, token := env.RegisterUser(t)

	resp, err := env.User.BatchGetUserInfo(ctx, WithAuth(token, &apiv1.BatchGetUserInfoRequest{
		UserIds: []int32{userID},
	}))
	require.NoError(t, err)
	assert.Contains(t, resp.Msg.Users, userID)
}

func TestUser_ListAndRemoveDevice(t *testing.T) {
	ctx := context.Background()
	phone := RandomPhone()

	// Register with CLI device.
	reqResp, err := env.Auth.RequestVerifyCode(ctx, connect.NewRequest(&apiv1.RequestVerifyCodeRequest{
		IdentityType: apiv1.IdentityType_IDENTITY_TYPE_PHONE, IdentityValue: phone,
	}))
	require.NoError(t, err)
	verifyResp, err := env.Auth.VerifyCode(ctx, connect.NewRequest(&apiv1.VerifyCodeRequest{
		VerifyToken: reqResp.Msg.VerifyToken, Code: testVerifyCode,
		DeviceInfo: &apiv1.DeviceInput{
			DeviceId: "e2e-dev1", DeviceType: sharedv1.DeviceType_DEVICE_TYPE_CLI,
			DeviceName: "E2E-1", DeviceModel: "Test", OsVersion: "Linux", AppVersion: "0.0.1",
		},
	}))
	require.NoError(t, err)
	token := verifyResp.Msg.AccessToken

	// Setup password and login from a second device (WEB to avoid eviction).
	_, err = env.Auth.SetupPassword(ctx, WithAuth(token, &apiv1.SetupPasswordRequest{NewPassword: "E2eTest@1234"}))
	require.NoError(t, err)
	_, err = env.Auth.LoginPassword(ctx, connect.NewRequest(&apiv1.LoginPasswordRequest{
		IdentityType: apiv1.IdentityType_IDENTITY_TYPE_PHONE, IdentityValue: phone, Password: "E2eTest@1234",
		DeviceInfo: &apiv1.DeviceInput{
			DeviceId: "e2e-dev2", DeviceType: sharedv1.DeviceType_DEVICE_TYPE_WEB,
			DeviceName: "E2E-2", DeviceModel: "Test", OsVersion: "Linux", AppVersion: "0.0.1",
		},
	}))
	require.NoError(t, err)

	// List devices — should have 2.
	listResp, err := env.User.ListDevices(ctx, WithAuth(token, &apiv1.ListDevicesRequest{}))
	require.NoError(t, err)
	assert.Len(t, listResp.Msg.Devices, 2)

	// Remove the second device.
	_, err = env.User.RemoveDevice(ctx, WithAuth(token, &apiv1.RemoveDeviceRequest{DeviceId: "e2e-dev2", SessionId: listedLogin(t, token, "e2e-dev2")}))
	require.NoError(t, err)

	// List again — should have 1.
	listResp, err = env.User.ListDevices(ctx, WithAuth(token, &apiv1.ListDevicesRequest{}))
	require.NoError(t, err)
	assert.Len(t, listResp.Msg.Devices, 1)
}

// ── WebSocket push tests ──

func TestUser_WS_ProfileUpdatePush(t *testing.T) {
	ctx := context.Background()

	phoneB := RandomPhone()
	_, tokenB1 := env.RegisterUserWithDevice(t, phoneB, "b-dev1")
	tokenB2 := env.LoginDevice(t, phoneB, "b-dev2")

	wsB1 := ConnectWS(t, env.GatewayWSURL, tokenB1, "b-dev1")
	wsB2 := ConnectWS(t, env.GatewayWSURL, tokenB2, "b-dev2")
	time.Sleep(300 * time.Millisecond)
	wsB1.DrainUpdates()
	wsB2.DrainUpdates()

	nick := "New Nickname"
	_, err := env.User.UpdateProfile(ctx, WithAuth(tokenB1, &apiv1.UpdateProfileRequest{Nickname: &nick}))
	require.NoError(t, err)

	// B receives UserProfileUpdated on both own devices (self-only push).
	for _, ws := range []*WSClient{wsB1, wsB2} {
		sn := ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			return sn.GetUserProfileUpdated() != nil
		})
		assert.Equal(t, "New Nickname", *sn.GetUserProfileUpdated().NewNickname)
	}
}

// ── WS push: SetUsername multi-device ──

func TestUser_WS_SetUsernamePush(t *testing.T) {
	ctx := context.Background()
	phone := RandomPhone()
	userID, token1 := env.RegisterUserWithDevice(t, phone, "su-dev1")
	token2 := env.LoginDevice(t, phone, "su-dev2")

	ws1 := ConnectWS(t, env.GatewayWSURL, token1, "su-dev1")
	ws2 := ConnectWS(t, env.GatewayWSURL, token2, "su-dev2")
	time.Sleep(300 * time.Millisecond)
	ws1.DrainUpdates()
	ws2.DrainUpdates()

	username := fmt.Sprintf("e2e_ws_user_%d", userID)
	_, err := env.User.SetUsername(ctx, WithAuth(token1, &apiv1.SetUsernameRequest{Username: username}))
	require.NoError(t, err)

	// Both devices should receive UsernameChangedEvent.
	for _, ws := range []*WSClient{ws1, ws2} {
		sn := ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			return sn.GetUsernameChanged() != nil
		})
		assert.Equal(t, username, sn.GetUsernameChanged().NewUsername)
	}
}

// ── Error scenario tests ──

func TestUser_Error_UsernameTaken(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)
	_, tokenB := env.RegisterUser(t)

	username := fmt.Sprintf("e2e_taken_%d", userIDA)
	_, err := env.User.SetUsername(ctx, WithAuth(tokenA, &apiv1.SetUsernameRequest{Username: username}))
	require.NoError(t, err)

	// B tries to set same username → should fail with USERNAME_TAKEN.
	_, err = env.User.SetUsername(ctx, WithAuth(tokenB, &apiv1.SetUsernameRequest{Username: username}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodeAlreadyExists)
}

func TestUser_Error_UsernameAlreadyChanged(t *testing.T) {
	ctx := context.Background()
	userID, token := env.RegisterUser(t)

	username1 := fmt.Sprintf("e2e_first_%d", userID)
	_, err := env.User.SetUsername(ctx, WithAuth(token, &apiv1.SetUsernameRequest{Username: username1}))
	require.NoError(t, err)

	// Try to change again → should fail with USERNAME_ALREADY_CHANGED.
	username2 := fmt.Sprintf("e2e_second_%d", userID)
	_, err = env.User.SetUsername(ctx, WithAuth(token, &apiv1.SetUsernameRequest{Username: username2}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodeFailedPrecondition)
}

func TestUser_Error_CannotRemoveCurrentDevice(t *testing.T) {
	ctx := context.Background()
	phone := RandomPhone()
	_, token := env.RegisterUserWithDevice(t, phone, "e2e-cur-dev")

	// Try to remove current device → should fail.
	_, err := env.User.RemoveDevice(ctx, WithAuth(token, &apiv1.RemoveDeviceRequest{DeviceId: "e2e-cur-dev", SessionId: listedLogin(t, token, "e2e-cur-dev")}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodeInvalidArgument)
}

func listedLogin(t *testing.T, token, device string) string {
	t.Helper()
	res, err := env.User.ListDevices(t.Context(), WithAuth(token, &apiv1.ListDevicesRequest{}))
	require.NoError(t, err)
	for _, d := range res.Msg.Devices {
		if d.DeviceId == device {
			require.NotEmpty(t, d.SessionId)
			return d.SessionId
		}
	}
	t.Fatal("missing device")
	return ""
}

func TestUser_LoginScopedRemoval(t *testing.T) {
	ctx := t.Context()
	phone := RandomPhone()
	_, actor := env.RegisterUserWithDevice(t, phone, "actor")
	_, err := env.Auth.SetupPassword(ctx, WithAuth(actor, &apiv1.SetupPasswordRequest{NewPassword: "E2eTest@1234"}))
	require.NoError(t, err)
	login := func() *apiv1.LoginPasswordResponse {
		res, e := env.Auth.LoginPassword(ctx, connect.NewRequest(&apiv1.LoginPasswordRequest{
			IdentityType: apiv1.IdentityType_IDENTITY_TYPE_PHONE, IdentityValue: phone, Password: "E2eTest@1234",
			DeviceInfo: &apiv1.DeviceInput{DeviceId: "remote", DeviceType: sharedv1.DeviceType_DEVICE_TYPE_WEB, DeviceName: "Remote", DeviceModel: "Test", OsVersion: "Linux", AppVersion: "0.0.1"}}))
		require.NoError(t, e)
		return res.Msg
	}
	revoke := func(token, sid string) error {
		_, e := env.User.RemoveDevice(ctx, WithAuth(token, &apiv1.RemoveDeviceRequest{DeviceId: "remote", SessionId: sid}))
		return e
	}
	denied := func(token string) {
		_, e := env.User.ListDevices(ctx, WithAuth(token, &apiv1.ListDevicesRequest{}))
		require.Error(t, e)
		assertConnectCode(t, e, connect.CodeUnauthenticated)
	}
	closed := func(ws *WSClient) {
		select {
		case <-ws.closed:
		case <-time.After(wsTimeout):
			t.Fatal("revoked connection stayed open")
		}
	}
	old := login()
	original := listedLogin(t, actor, "remote")
	oldWS := ConnectWS(t, env.GatewayWSURL, old.AccessToken, "remote")
	fresh := login()
	freshWS := ConnectWS(t, env.GatewayWSURL, fresh.AccessToken, "remote")
	closed(oldWS)
	denied(old.AccessToken)
	sid := listedLogin(t, actor, "remote")
	require.NotEqual(t, original, sid)
	assertConnectCode(t, revoke(actor, original), connect.CodeNotFound)
	assertConnectCode(t, revoke(actor, ""), connect.CodeInvalidArgument)
	_, other := env.RegisterUserWithDevice(t, RandomPhone(), "other")
	assertConnectCode(t, revoke(other, sid), connect.CodeNotFound)
	_, err = env.Auth.RefreshToken(ctx, connect.NewRequest(&apiv1.RefreshTokenRequest{RefreshToken: old.RefreshToken}))
	require.Error(t, err)
	pair, err := env.Auth.RefreshToken(ctx, connect.NewRequest(&apiv1.RefreshTokenRequest{RefreshToken: fresh.RefreshToken}))
	require.NoError(t, err)
	require.Equal(t, sid, listedLogin(t, pair.Msg.AccessToken, "remote"))
	select {
	case <-freshWS.closed:
		t.Fatal("replacement disconnected")
	default:
	}
	require.NoError(t, revoke(actor, sid))
	closed(freshWS)
	denied(fresh.AccessToken)
	denied(pair.Msg.AccessToken)
	_, err = env.Auth.RefreshToken(ctx, connect.NewRequest(&apiv1.RefreshTokenRequest{RefreshToken: pair.Msg.RefreshToken}))
	require.Error(t, err)
}
