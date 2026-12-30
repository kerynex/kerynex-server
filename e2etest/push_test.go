//go:build e2e

package e2etest

import (
	"context"
	"crypto/rand"
	"testing"

	"connectrpc.com/connect"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/require"
)

func TestPush_RegisterAndUnregisterToken(t *testing.T) {
	ctx := context.Background()
	phone := RandomPhone()

	// Register user manually to know the device_id.
	reqResp, err := env.Auth.RequestVerifyCode(ctx, connect.NewRequest(&apiv1.RequestVerifyCodeRequest{
		IdentityType: apiv1.IdentityType_IDENTITY_TYPE_PHONE, IdentityValue: phone,
	}))
	require.NoError(t, err)
	deviceID := "e2e-push-" + phone
	verifyResp, err := env.Auth.VerifyCode(ctx, connect.NewRequest(&apiv1.VerifyCodeRequest{
		VerifyToken: reqResp.Msg.VerifyToken, Code: testVerifyCode,
		DeviceInfo: &apiv1.DeviceInput{
			DeviceId: deviceID, DeviceType: sharedv1.DeviceType_DEVICE_TYPE_CLI,
			DeviceName: "E2E", DeviceModel: "Test", OsVersion: "Linux", AppVersion: "0.0.1",
		},
	}))
	require.NoError(t, err)
	token := verifyResp.Msg.AccessToken

	// Register push token using the same device_id.
	_, err = env.Push.RegisterToken(ctx, WithAuth(token, &apiv1.RegisterTokenRequest{
		DeviceId: deviceID,
		Token:    rand.Text(),
		Platform: sharedv1.PushPlatform_PUSH_PLATFORM_FCM,
	}))
	require.NoError(t, err)

	// Unregister push token.
	_, err = env.Push.UnregisterToken(ctx, WithAuth(token, &apiv1.UnregisterTokenRequest{
		DeviceId: deviceID,
	}))
	require.NoError(t, err)
}
