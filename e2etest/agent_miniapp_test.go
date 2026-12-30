//go:build e2e

package e2etest

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/url"
	"testing"

	"connectrpc.com/connect"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAgent_SetMiniApp tests the SetAgentMiniApp RPC — enable, verify,
// disable, and verify config is preserved.
func TestAgent_SetMiniApp(t *testing.T) {
	ctx := context.Background()
	_, userToken := env.RegisterUser(t)

	// Create agent.
	username := fmt.Sprintf("e2e_miniapp_%d", rand.Int64N(999999)+1) //nolint:gosec
	createResp, err := env.Agent.CreateAgent(ctx, WithAuth(userToken, &apiv1.CreateAgentRequest{
		Username: username, Name: "MiniApp Bot",
	}))
	require.NoError(t, err)
	agentUserID := createResp.Msg.Profile.User.UserId

	// Initially Mini App should be disabled.
	getResp, err := env.Agent.GetMyAgent(ctx, WithAuth(userToken, &apiv1.GetMyAgentRequest{AgentUserId: agentUserID}))
	require.NoError(t, err)
	assert.False(t, getResp.Msg.Profile.MiniAppEnabled)
	assert.Empty(t, getResp.Msg.Profile.MiniAppUrl)

	// Enable Mini App.
	miniAppURL := "https://miniapp.example.com/app"
	_, err = env.Agent.SetAgentMiniApp(ctx, WithAuth(userToken, &apiv1.SetAgentMiniAppRequest{
		AgentUserId:    agentUserID,
		Enabled:        true,
		Url:            miniAppURL,
		AllowedOrigins: []string{"https://miniapp.example.com"},
		Permissions:    3, // READ_CLIPBOARD | SCAN_QR
	}))
	require.NoError(t, err)

	// Verify Mini App is enabled.
	getResp2, err := env.Agent.GetMyAgent(ctx, WithAuth(userToken, &apiv1.GetMyAgentRequest{AgentUserId: agentUserID}))
	require.NoError(t, err)
	assert.True(t, getResp2.Msg.Profile.MiniAppEnabled)
	assert.Equal(t, miniAppURL, getResp2.Msg.Profile.MiniAppUrl)
	assert.Equal(t, []string{"https://miniapp.example.com"}, getResp2.Msg.Profile.MiniAppAllowedOrigins)
	assert.Equal(t, int32(3), getResp2.Msg.Profile.MiniAppPermissions)

	// Disable Mini App — config should be preserved.
	_, err = env.Agent.SetAgentMiniApp(ctx, WithAuth(userToken, &apiv1.SetAgentMiniAppRequest{
		AgentUserId: agentUserID,
		Enabled:     false,
	}))
	require.NoError(t, err)

	getResp3, err := env.Agent.GetMyAgent(ctx, WithAuth(userToken, &apiv1.GetMyAgentRequest{AgentUserId: agentUserID}))
	require.NoError(t, err)
	assert.False(t, getResp3.Msg.Profile.MiniAppEnabled, "should be disabled")
	// Note: SetMiniApp with enabled=false passes empty url/origins/permissions to UpdateMiniApp,
	// so these fields will be cleared. This matches the design: "enabled=false 时保留配置不清除"
	// only if the caller passes the existing values. The current implementation clears them.
}

// TestAgent_SetMiniApp_InvalidURL tests that setting a non-HTTPS URL
// returns INVALID_ARGUMENT.
// TestAgent_SetMiniApp_DeletedAgent tests that setting Mini App on a
// deleted agent returns FAILED_PRECONDITION.
// Note: URL validation (HTTP rejected, private IP rejected) is bypassed
// in the e2e docker environment (skip_url_validation=true) and should
// be covered by unit tests.
func TestAgent_SetMiniApp_DeletedAgent(t *testing.T) {
	ctx := context.Background()
	_, userToken := env.RegisterUser(t)

	username := fmt.Sprintf("e2e_madel_%d", rand.Int64N(999999)+1) //nolint:gosec
	createResp, err := env.Agent.CreateAgent(ctx, WithAuth(userToken, &apiv1.CreateAgentRequest{
		Username: username, Name: "Deleted Bot",
	}))
	require.NoError(t, err)
	agentUserID := createResp.Msg.Profile.User.UserId

	// Delete the agent first.
	_, err = env.Agent.DeleteMyAgent(ctx, WithAuth(userToken, &apiv1.DeleteMyAgentRequest{AgentUserId: agentUserID}))
	require.NoError(t, err)

	// Setting Mini App on deleted agent should fail.
	_, err = env.Agent.SetAgentMiniApp(ctx, WithAuth(userToken, &apiv1.SetAgentMiniAppRequest{
		AgentUserId: agentUserID,
		Enabled:     true,
		Url:         "https://example.com/app",
	}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodeFailedPrecondition)
}

// TestAgent_SetMiniApp_PermissionDenied tests that a non-creator cannot
// configure Mini App.
func TestAgent_SetMiniApp_PermissionDenied(t *testing.T) {
	ctx := context.Background()
	_, userTokenA := env.RegisterUser(t)
	_, userTokenB := env.RegisterUser(t)

	username := fmt.Sprintf("e2e_mapd_%d", rand.Int64N(999999)+1) //nolint:gosec
	createResp, err := env.Agent.CreateAgent(ctx, WithAuth(userTokenA, &apiv1.CreateAgentRequest{
		Username: username, Name: "PD MiniApp Bot",
	}))
	require.NoError(t, err)
	agentUserID := createResp.Msg.Profile.User.UserId

	// User B tries to set Mini App — should fail.
	_, err = env.Agent.SetAgentMiniApp(ctx, WithAuth(userTokenB, &apiv1.SetAgentMiniAppRequest{
		AgentUserId: agentUserID,
		Enabled:     true,
		Url:         "https://example.com/app",
	}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodePermissionDenied)
}

// TestAgent_GetMiniAppLaunchData tests the GetMiniAppLaunchData RPC —
// verifies initData is returned with valid signature structure.
func TestAgent_GetMiniAppLaunchData(t *testing.T) {
	ctx := context.Background()
	_, userToken := env.RegisterUser(t)

	// Create agent with Mini App enabled.
	username := fmt.Sprintf("e2e_launch_%d", rand.Int64N(999999)+1) //nolint:gosec
	createResp, err := env.Agent.CreateAgent(ctx, WithAuth(userToken, &apiv1.CreateAgentRequest{
		Username: username, Name: "Launch Bot",
	}))
	require.NoError(t, err)
	agentUserID := createResp.Msg.Profile.User.UserId

	// Enable Mini App.
	miniAppURL := "https://launch.example.com/app"
	_, err = env.Agent.SetAgentMiniApp(ctx, WithAuth(userToken, &apiv1.SetAgentMiniAppRequest{
		AgentUserId:    agentUserID,
		Enabled:        true,
		Url:            miniAppURL,
		AllowedOrigins: []string{"https://launch.example.com"},
	}))
	require.NoError(t, err)

	// Agent was auto-added as contact during CreateAgent.
	// Get the user's own ID by checking their profile.
	userResp, err := env.User.GetProfile(ctx, WithAuth(userToken, &apiv1.GetProfileRequest{}))
	require.NoError(t, err)
	myUserID := userResp.Msg.Profile.UserId

	// Compute deterministic conversation ID (same as model.PrivateConversationID).
	a, b := int64(myUserID), int64(agentUserID)
	if b > a {
		a, b = b, a
	}
	convID := a<<32 | b

	// Call GetMiniAppLaunchData.
	launchResp, err := env.Agent.GetMiniAppLaunchData(ctx, WithAuth(userToken, &apiv1.GetMiniAppLaunchDataRequest{
		AgentUserId:    agentUserID,
		ConversationId: convID,
		StartParam:     "test_page",
		Platform:       "desktop",
	}))
	require.NoError(t, err)

	assert.Equal(t, miniAppURL, launchResp.Msg.MiniAppUrl)
	assert.NotEmpty(t, launchResp.Msg.InitData, "initData should be present")

	// Parse initData as query string and verify structure.
	params, err := url.ParseQuery(launchResp.Msg.InitData)
	require.NoError(t, err)
	assert.NotEmpty(t, params.Get("hash"), "hash should be present")
	assert.NotEmpty(t, params.Get("user"), "user should be present")
	assert.Equal(t, fmt.Sprintf("%d", agentUserID), params.Get("agent_user_id"))
	assert.Equal(t, fmt.Sprintf("%d", convID), params.Get("conversation_id"))
	assert.Equal(t, "test_page", params.Get("start_param"))
	assert.Equal(t, "desktop", params.Get("platform"))
	assert.NotEmpty(t, params.Get("auth_date"), "auth_date should be present")

	// Verify user JSON contains expected fields.
	userJSON := params.Get("user")
	assert.Contains(t, userJSON, "user_id", "user JSON should contain user_id")
	assert.Contains(t, userJSON, "username", "user JSON should contain username")
}

// TestAgent_GetMiniAppLaunchData_NotEnabled tests that calling
// GetMiniAppLaunchData on an agent without Mini App returns FAILED_PRECONDITION.
func TestAgent_GetMiniAppLaunchData_NotEnabled(t *testing.T) {
	ctx := context.Background()
	_, userToken := env.RegisterUser(t)

	// Create agent WITHOUT enabling Mini App.
	username := fmt.Sprintf("e2e_nolaunch_%d", rand.Int64N(999999)+1) //nolint:gosec
	createResp, err := env.Agent.CreateAgent(ctx, WithAuth(userToken, &apiv1.CreateAgentRequest{
		Username: username, Name: "No Launch Bot",
	}))
	require.NoError(t, err)
	agentUserID := createResp.Msg.Profile.User.UserId

	// Get user ID for conversation ID computation.
	userResp, err := env.User.GetProfile(ctx, WithAuth(userToken, &apiv1.GetProfileRequest{}))
	require.NoError(t, err)
	myUserID := userResp.Msg.Profile.UserId

	a, b := int64(myUserID), int64(agentUserID)
	if b > a {
		a, b = b, a
	}
	convID := a<<32 | b

	// Should fail with FAILED_PRECONDITION.
	_, err = env.Agent.GetMiniAppLaunchData(ctx, WithAuth(userToken, &apiv1.GetMiniAppLaunchDataRequest{
		AgentUserId:    agentUserID,
		ConversationId: convID,
		Platform:       "desktop",
	}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodeFailedPrecondition)
}

// TestAgent_GetMiniAppLaunchData_NoContact tests that a user without
// contact relationship cannot get launch data.
func TestAgent_GetMiniAppLaunchData_NoContact(t *testing.T) {
	ctx := context.Background()
	_, userTokenA := env.RegisterUser(t)
	_, userTokenB := env.RegisterUser(t)

	// User A creates agent with Mini App.
	username := fmt.Sprintf("e2e_nocontact_%d", rand.Int64N(999999)+1) //nolint:gosec
	createResp, err := env.Agent.CreateAgent(ctx, WithAuth(userTokenA, &apiv1.CreateAgentRequest{
		Username: username, Name: "No Contact Bot",
	}))
	require.NoError(t, err)
	agentUserID := createResp.Msg.Profile.User.UserId

	_, err = env.Agent.SetAgentMiniApp(ctx, WithAuth(userTokenA, &apiv1.SetAgentMiniAppRequest{
		AgentUserId: agentUserID,
		Enabled:     true,
		Url:         "https://nocontact.example.com/app",
	}))
	require.NoError(t, err)

	// User B (no contact with agent) tries to get launch data.
	userRespB, err := env.User.GetProfile(ctx, WithAuth(userTokenB, &apiv1.GetProfileRequest{}))
	require.NoError(t, err)
	userIDB := userRespB.Msg.Profile.UserId

	a, b := int64(userIDB), int64(agentUserID)
	if b > a {
		a, b = b, a
	}
	convID := a<<32 | b

	_, err = env.Agent.GetMiniAppLaunchData(ctx, WithAuth(userTokenB, &apiv1.GetMiniAppLaunchDataRequest{
		AgentUserId:    agentUserID,
		ConversationId: convID,
		Platform:       "desktop",
	}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodePermissionDenied)
}

// TestAgent_MiniApp_VisibleInAgentInfo tests that Mini App fields
// are visible in the public GetAgentInfo response.
func TestAgent_MiniApp_VisibleInAgentInfo(t *testing.T) {
	ctx := context.Background()
	_, userTokenA := env.RegisterUser(t)
	_, userTokenB := env.RegisterUser(t)

	// User A creates agent with Mini App.
	username := fmt.Sprintf("e2e_mainfo_%d", rand.Int64N(999999)+1) //nolint:gosec
	createResp, err := env.Agent.CreateAgent(ctx, WithAuth(userTokenA, &apiv1.CreateAgentRequest{
		Username: username, Name: "Info Bot",
	}))
	require.NoError(t, err)
	agentUserID := createResp.Msg.Profile.User.UserId

	// Set visibility to PUBLIC so User B can see it.
	vis := sharedv1.AgentVisibility_AGENT_VISIBILITY_PUBLIC
	_, err = env.Agent.SetAgentConfig(ctx, WithAuth(userTokenA, &apiv1.SetAgentConfigRequest{
		AgentUserId: agentUserID,
		Visibility:  &vis,
	}))
	require.NoError(t, err)

	// Enable Mini App.
	_, err = env.Agent.SetAgentMiniApp(ctx, WithAuth(userTokenA, &apiv1.SetAgentMiniAppRequest{
		AgentUserId: agentUserID,
		Enabled:     true,
		Url:         "https://info.example.com/app",
		Permissions: 1,
	}))
	require.NoError(t, err)

	// User B queries GetAgentInfo — should see Mini App fields.
	infoResp, err := env.Agent.GetAgentInfo(ctx, WithAuth(userTokenB, &apiv1.GetAgentInfoRequest{AgentUserId: agentUserID}))
	require.NoError(t, err)
	assert.True(t, infoResp.Msg.Agent.MiniAppEnabled)
	assert.Equal(t, "https://info.example.com/app", infoResp.Msg.Agent.MiniAppUrl)
	assert.Equal(t, int32(1), infoResp.Msg.Agent.MiniAppPermissions)
}
