//go:build e2e

// Package e2etest provides end-to-end integration tests for the Kerynex
// backend API. Tests call the running server via Connect RPC clients
// and require a fully operational docker compose environment.
//
// Run: go test -tags e2e -v -count=1 ./e2etest/...
package e2etest

import (
	"context"
	"fmt"
	"math/rand/v2"
	"testing"

	"connectrpc.com/connect"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	"github.com/kerynex/kerynex-proto/gen/go/api/v1/apiv1connect"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// env is the shared test environment, initialized once in TestMain.
var env *Env

// agentRootUserID is resolved once at startup by searching for the
// "agentroot" username. Tests should use this instead of hardcoding 1.
var agentRootUserID int32

// Env holds Connect RPC clients for all services.
type Env struct {
	Help         apiv1connect.HelpServiceClient
	Tasks        apiv1connect.TaskServiceClient
	Activity     apiv1connect.ActivityServiceClient
	Workspace    apiv1connect.WorkspaceServiceClient
	Safety       apiv1connect.SafetyServiceClient
	Auth         apiv1connect.AuthServiceClient
	User         apiv1connect.UserServiceClient
	Contact      apiv1connect.ContactServiceClient
	Conversation apiv1connect.ConversationServiceClient
	Message      apiv1connect.MessageServiceClient
	Group        apiv1connect.GroupServiceClient
	Agent        apiv1connect.AgentServiceClient
	Sync         apiv1connect.SyncServiceClient
	Push         apiv1connect.PushServiceClient
	Media        apiv1connect.MediaServiceClient
	GatewayWSURL string // ws://host:port for WebSocket tests
	ServerAddr   string // http://host:port for api/v1 clients
}

// WithAuth returns a connect.Request with the Authorization header set.
func WithAuth[T any](token string, msg *T) *connect.Request[T] {
	req := connect.NewRequest(msg)
	req.Header().Set("Authorization", "Bearer "+token)
	return req
}

// RegisterUser creates a new user via verify-code flow and returns
// the user ID and access token.
func (e *Env) RegisterUser(t *testing.T) (int32, string) {
	t.Helper()
	ctx := context.Background()
	phone := RandomPhone()

	// Request verify code.
	reqResp, err := e.Auth.RequestVerifyCode(ctx, connect.NewRequest(&apiv1.RequestVerifyCodeRequest{
		IdentityType:  apiv1.IdentityType_IDENTITY_TYPE_PHONE,
		IdentityValue: phone,
	}))
	require.NoError(t, err)

	// Use the isolated environment's verification code.
	verifyResp, err := e.Auth.VerifyCode(ctx, connect.NewRequest(&apiv1.VerifyCodeRequest{
		VerifyToken: reqResp.Msg.VerifyToken,
		Code:        testVerifyCode,
		DeviceInfo: &apiv1.DeviceInput{
			DeviceId:    "e2e-" + phone,
			DeviceType:  sharedv1.DeviceType_DEVICE_TYPE_CLI,
			DeviceName:  "E2E",
			DeviceModel: "Test",
			OsVersion:   "Linux",
			AppVersion:  "0.0.1",
		},
	}))
	require.NoError(t, err)
	require.Positive(t, verifyResp.Msg.UserId)
	require.NotEmpty(t, verifyResp.Msg.AccessToken)

	return verifyResp.Msg.UserId, verifyResp.Msg.AccessToken
}

// MakeFriends establishes a contact relationship between two users
// and returns the deterministic private conversation ID.
func (e *Env) MakeFriends(t *testing.T, tokenA, tokenB string, userIDA, userIDB int32) int64 {
	t.Helper()
	ctx := context.Background()

	// Send friend request A → B.
	frResp, err := e.Contact.SendFriendRequest(ctx, WithAuth(tokenA, &apiv1.SendFriendRequestRequest{
		TargetUserId: userIDB,
		Message:      "e2e",
	}))
	require.NoError(t, err)

	// Accept B.
	_, err = e.Contact.AcceptFriendRequest(ctx, WithAuth(tokenB, &apiv1.AcceptFriendRequestRequest{
		RequestId: frResp.Msg.RequestId,
	}))
	require.NoError(t, err)

	// Compute deterministic conversation ID.
	a, b := int64(userIDA), int64(userIDB)
	if b > a {
		a, b = b, a
	}
	return a<<32 | b
}

// RandomPhone generates a random valid E.164 phone number.
// Uses known-valid Chinese mobile prefixes to pass phonenumbers.IsValidNumber.
func RandomPhone() string {
	prefixes := []string{"138", "139", "150", "151", "152", "158", "159", "186", "187", "188"}
	prefix := prefixes[rand.IntN(len(prefixes))]   //nolint:gosec // Synthetic test identity, never a credential.
	subscriber := rand.Int64N(90000000) + 10000000 //nolint:gosec // Synthetic subscriber number.
	return fmt.Sprintf("+86%s%08d", prefix, subscriber)
}

// assertConnectCode checks that the error is a Connect RPC error with the expected code.
func assertConnectCode(t *testing.T, err error, code connect.Code) {
	t.Helper()
	var connectErr *connect.Error
	require.ErrorAs(t, err, &connectErr, "expected connect.Error, got %T: %v", err, err)
	assert.Equal(t, code, connectErr.Code(), "expected code %s, got %s: %s", code, connectErr.Code(), connectErr.Message())
}
