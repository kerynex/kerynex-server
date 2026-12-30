//go:build e2e

package e2etest

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"connectrpc.com/connect"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAgent_CreateAgent_API tests the CreateAgent developer management RPC
// (user_only), verifying it returns a complete AgentProfile, token, and secret_key.
func TestAgent_CreateAgent_API(t *testing.T) {
	ctx := context.Background()
	_, userToken := env.RegisterUser(t)

	username := fmt.Sprintf("e2e_create_%d", rand.Int64N(999999)+1) //nolint:gosec
	resp, err := env.Agent.CreateAgent(ctx, WithAuth(userToken, &apiv1.CreateAgentRequest{
		Username:  username,
		Name:      "Create Test Bot",
		Signature: "test signature",
	}))
	require.NoError(t, err)

	// Verify response contains all expected fields.
	assert.NotNil(t, resp.Msg.Profile, "profile should be present")
	assert.NotEmpty(t, resp.Msg.Token, "token should be present")
	assert.True(t, strings.HasPrefix(resp.Msg.Token, "kxa_"), "token should have kxa_ prefix")
	assert.NotEmpty(t, resp.Msg.SecretKey, "secret_key should be present")

	p := resp.Msg.Profile
	assert.Equal(t, username, p.User.Username)
	assert.Equal(t, "Create Test Bot", p.User.Nickname)
	assert.Equal(t, sharedv1.AgentStatus_AGENT_STATUS_ACTIVE, p.Status)
	assert.NotEmpty(t, p.SecretKeyPrefix, "secret_key_prefix should be present")
	assert.NotEmpty(t, p.TokenPrefix, "token_prefix should be present")
}

// TestAgent_CreateAgent_DuplicateUsername tests that creating an agent
// with a duplicate username returns an error.
func TestAgent_CreateAgent_DuplicateUsername(t *testing.T) {
	ctx := context.Background()
	_, userToken := env.RegisterUser(t)

	username := fmt.Sprintf("e2e_dup_%d", rand.Int64N(999999)+1) //nolint:gosec

	// First creation should succeed.
	_, err := env.Agent.CreateAgent(ctx, WithAuth(userToken, &apiv1.CreateAgentRequest{
		Username: username, Name: "Bot 1",
	}))
	require.NoError(t, err)

	// Second creation with same username should fail.
	_, err = env.Agent.CreateAgent(ctx, WithAuth(userToken, &apiv1.CreateAgentRequest{
		Username: username, Name: "Bot 2",
	}))
	require.Error(t, err)
}

// TestAgent_ListMyAgents tests the ListMyAgents developer management RPC.
func TestAgent_ListMyAgents(t *testing.T) {
	ctx := context.Background()
	_, userToken := env.RegisterUser(t)

	// Create two agents.
	username1 := fmt.Sprintf("e2e_list1_%d", rand.Int64N(999999)+1) //nolint:gosec
	username2 := fmt.Sprintf("e2e_list2_%d", rand.Int64N(999999)+1) //nolint:gosec
	_, err := env.Agent.CreateAgent(ctx, WithAuth(userToken, &apiv1.CreateAgentRequest{
		Username: username1, Name: "List Bot 1",
	}))
	require.NoError(t, err)
	_, err = env.Agent.CreateAgent(ctx, WithAuth(userToken, &apiv1.CreateAgentRequest{
		Username: username2, Name: "List Bot 2",
	}))
	require.NoError(t, err)

	// List should return at least 2 agents.
	listResp, err := env.Agent.ListMyAgents(ctx, WithAuth(userToken, &apiv1.ListMyAgentsRequest{}))
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(listResp.Msg.Agents), 2, "should have at least 2 agents")

	// Verify both agents are in the list.
	usernames := make(map[string]bool)
	for _, a := range listResp.Msg.Agents {
		usernames[a.User.Username] = true
	}
	assert.True(t, usernames[username1], "agent 1 should be in list")
	assert.True(t, usernames[username2], "agent 2 should be in list")
}

// TestAgent_ListMyAgents_OtherUserCannotSee tests that a different user
// cannot see agents created by another user.
func TestAgent_ListMyAgents_OtherUserCannotSee(t *testing.T) {
	ctx := context.Background()
	_, userTokenA := env.RegisterUser(t)
	_, userTokenB := env.RegisterUser(t)

	// User A creates an agent.
	username := fmt.Sprintf("e2e_priv_%d", rand.Int64N(999999)+1) //nolint:gosec
	_, err := env.Agent.CreateAgent(ctx, WithAuth(userTokenA, &apiv1.CreateAgentRequest{
		Username: username, Name: "Private Bot",
	}))
	require.NoError(t, err)

	// User B's list should not contain User A's agent.
	listResp, err := env.Agent.ListMyAgents(ctx, WithAuth(userTokenB, &apiv1.ListMyAgentsRequest{}))
	require.NoError(t, err)
	for _, a := range listResp.Msg.Agents {
		assert.NotEqual(t, username, a.User.Username, "user B should not see user A's agent")
	}
}

// TestAgent_RegenerateSecretKey tests the RegenerateAgentSecretKey RPC.
func TestAgent_RegenerateSecretKey(t *testing.T) {
	ctx := context.Background()
	_, userToken := env.RegisterUser(t)

	// Create agent.
	username := fmt.Sprintf("e2e_rsk_%d", rand.Int64N(999999)+1) //nolint:gosec
	createResp, err := env.Agent.CreateAgent(ctx, WithAuth(userToken, &apiv1.CreateAgentRequest{
		Username: username, Name: "RSK Bot",
	}))
	require.NoError(t, err)
	agentUserID := createResp.Msg.Profile.User.UserId
	oldSecretKey := createResp.Msg.SecretKey

	// Regenerate secret key.
	rskResp, err := env.Agent.RegenerateAgentSecretKey(ctx, WithAuth(userToken, &apiv1.RegenerateAgentSecretKeyRequest{
		AgentUserId: agentUserID,
	}))
	require.NoError(t, err)
	newSecretKey := rskResp.Msg.SecretKey

	assert.NotEmpty(t, newSecretKey, "new secret_key should be present")
	assert.NotEqual(t, oldSecretKey, newSecretKey, "new secret_key should differ from old")

	// Verify GetMyAgent shows updated prefix.
	getResp, err := env.Agent.GetMyAgent(ctx, WithAuth(userToken, &apiv1.GetMyAgentRequest{AgentUserId: agentUserID}))
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(newSecretKey, strings.TrimSuffix(getResp.Msg.Profile.SecretKeyPrefix, "...")),
		"secret_key_prefix should match new key")
}

// TestAgent_RegenerateSecretKey_PermissionDenied tests that a non-creator
// cannot regenerate the secret key.
func TestAgent_RegenerateSecretKey_PermissionDenied(t *testing.T) {
	ctx := context.Background()
	_, userTokenA := env.RegisterUser(t)
	_, userTokenB := env.RegisterUser(t)

	// User A creates agent.
	username := fmt.Sprintf("e2e_rskpd_%d", rand.Int64N(999999)+1) //nolint:gosec
	createResp, err := env.Agent.CreateAgent(ctx, WithAuth(userTokenA, &apiv1.CreateAgentRequest{
		Username: username, Name: "RSK PD Bot",
	}))
	require.NoError(t, err)
	agentUserID := createResp.Msg.Profile.User.UserId

	// User B tries to regenerate — should fail.
	_, err = env.Agent.RegenerateAgentSecretKey(ctx, WithAuth(userTokenB, &apiv1.RegenerateAgentSecretKeyRequest{
		AgentUserId: agentUserID,
	}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodePermissionDenied)
}

// TestAgent_GetMyAgent tests the GetMyAgent developer management RPC.
func TestAgent_GetMyAgent(t *testing.T) {
	ctx := context.Background()
	_, userToken := env.RegisterUser(t)

	username := fmt.Sprintf("e2e_gma_%d", rand.Int64N(999999)+1) //nolint:gosec
	createResp, err := env.Agent.CreateAgent(ctx, WithAuth(userToken, &apiv1.CreateAgentRequest{
		Username:  username,
		Name:      "GetMyAgent Bot",
		Signature: "test sig",
	}))
	require.NoError(t, err)
	agentUserID := createResp.Msg.Profile.User.UserId

	getResp, err := env.Agent.GetMyAgent(ctx, WithAuth(userToken, &apiv1.GetMyAgentRequest{AgentUserId: agentUserID}))
	require.NoError(t, err)

	p := getResp.Msg.Profile
	assert.Equal(t, agentUserID, p.User.UserId)
	assert.Equal(t, username, p.User.Username)
	assert.Equal(t, "GetMyAgent Bot", p.User.Nickname)
	assert.Equal(t, sharedv1.AgentStatus_AGENT_STATUS_ACTIVE, p.Status)
	assert.NotEmpty(t, p.TokenPrefix, "token_prefix should be present")
	assert.NotEmpty(t, p.SecretKeyPrefix, "secret_key_prefix should be present")
	assert.Equal(t, sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBHOOK, p.DeliveryMode)
}

// TestAgent_DeleteMyAgent tests the DeleteMyAgent developer management RPC.
func TestAgent_DeleteMyAgent(t *testing.T) {
	ctx := context.Background()
	_, userToken := env.RegisterUser(t)

	username := fmt.Sprintf("e2e_dma_%d", rand.Int64N(999999)+1) //nolint:gosec
	createResp, err := env.Agent.CreateAgent(ctx, WithAuth(userToken, &apiv1.CreateAgentRequest{
		Username: username, Name: "Delete Bot",
	}))
	require.NoError(t, err)
	agentUserID := createResp.Msg.Profile.User.UserId

	// Delete the agent.
	_, err = env.Agent.DeleteMyAgent(ctx, WithAuth(userToken, &apiv1.DeleteMyAgentRequest{AgentUserId: agentUserID}))
	require.NoError(t, err)

	// ListMyAgents should show the agent with DELETED status (soft-delete).
	listResp, err := env.Agent.ListMyAgents(ctx, WithAuth(userToken, &apiv1.ListMyAgentsRequest{}))
	require.NoError(t, err)
	var found bool
	for _, a := range listResp.Msg.Agents {
		if a.User.UserId == agentUserID {
			assert.Equal(t, sharedv1.AgentStatus_AGENT_STATUS_DELETED, a.Status,
				"deleted agent should have DELETED status")
			found = true
			break
		}
	}
	assert.True(t, found, "deleted agent should still appear in ListMyAgents (soft-delete)")

	// GetAgentInfo should return NOT_FOUND for a deleted agent.
	_, err = env.Agent.GetAgentInfo(ctx, WithAuth(userToken, &apiv1.GetAgentInfoRequest{AgentUserId: agentUserID}))
	require.Error(t, err, "GetAgentInfo for deleted agent should return error")
}

// TestAgent_RegenerateAgentToken tests the RegenerateAgentToken RPC.
func TestAgent_RegenerateAgentToken(t *testing.T) {
	ctx := context.Background()
	_, userToken := env.RegisterUser(t)

	username := fmt.Sprintf("e2e_rat_%d", rand.Int64N(999999)+1) //nolint:gosec
	createResp, err := env.Agent.CreateAgent(ctx, WithAuth(userToken, &apiv1.CreateAgentRequest{
		Username: username, Name: "Token Bot",
	}))
	require.NoError(t, err)
	agentUserID := createResp.Msg.Profile.User.UserId
	oldToken := createResp.Msg.Token

	// Compute conversation ID for token verification.
	userResp, err := env.User.GetProfile(ctx, WithAuth(userToken, &apiv1.GetProfileRequest{}))
	require.NoError(t, err)
	myUserID := userResp.Msg.Profile.UserId
	a, b := int64(myUserID), int64(agentUserID)
	if b > a {
		a, b = b, a
	}
	convID := a<<32 | b

	// Regenerate token.
	regenResp, err := env.Agent.RegenerateAgentToken(ctx, WithAuth(userToken, &apiv1.RegenerateAgentTokenRequest{AgentUserId: agentUserID}))
	require.NoError(t, err)
	newToken := regenResp.Msg.Token
	assert.NotEmpty(t, newToken)
	assert.NotEqual(t, oldToken, newToken)

	// Old token should be invalid.
	msgClient := env.Message
	_, err = msgClient.SendMessage(ctx, withAgentAuth(oldToken, &apiv1.SendMessageRequest{
		ConversationId:  convID,
		ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{
			Type:    sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "should fail"}},
		},
	}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodeUnauthenticated)

	// New token should work.
	_, err = msgClient.SendMessage(ctx, withAgentAuth(newToken, &apiv1.SendMessageRequest{
		ConversationId:  convID,
		ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{
			Type:    sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "new token works"}},
		},
	}))
	require.NoError(t, err)
}

// TestAgent_SetAgentConfig_Visibility tests SetAgentConfig with visibility changes.
func TestAgent_SetAgentConfig_Visibility(t *testing.T) {
	ctx := context.Background()
	_, userToken := env.RegisterUser(t)

	username := fmt.Sprintf("e2e_vis_%d", rand.Int64N(999999)+1) //nolint:gosec
	createResp, err := env.Agent.CreateAgent(ctx, WithAuth(userToken, &apiv1.CreateAgentRequest{
		Username: username, Name: "Visibility Bot",
	}))
	require.NoError(t, err)
	agentUserID := createResp.Msg.Profile.User.UserId

	// Default should be PRIVATE.
	getResp, err := env.Agent.GetMyAgent(ctx, WithAuth(userToken, &apiv1.GetMyAgentRequest{AgentUserId: agentUserID}))
	require.NoError(t, err)
	assert.Equal(t, sharedv1.AgentVisibility_AGENT_VISIBILITY_PRIVATE, getResp.Msg.Profile.Visibility)

	// Set to PUBLIC.
	vis := sharedv1.AgentVisibility_AGENT_VISIBILITY_PUBLIC
	_, err = env.Agent.SetAgentConfig(ctx, WithAuth(userToken, &apiv1.SetAgentConfigRequest{
		AgentUserId: agentUserID,
		Visibility:  &vis,
	}))
	require.NoError(t, err)

	// Verify via GetMyAgent.
	getResp2, err := env.Agent.GetMyAgent(ctx, WithAuth(userToken, &apiv1.GetMyAgentRequest{AgentUserId: agentUserID}))
	require.NoError(t, err)
	assert.Equal(t, sharedv1.AgentVisibility_AGENT_VISIBILITY_PUBLIC, getResp2.Msg.Profile.Visibility)
}

// TestAgent_SetAgentConfig_Commands tests SetAgentConfig with commands.
func TestAgent_SetAgentConfig_Commands(t *testing.T) {
	ctx := context.Background()
	_, userToken := env.RegisterUser(t)

	username := fmt.Sprintf("e2e_cmd_%d", rand.Int64N(999999)+1) //nolint:gosec
	createResp, err := env.Agent.CreateAgent(ctx, WithAuth(userToken, &apiv1.CreateAgentRequest{
		Username: username, Name: "Commands Bot",
	}))
	require.NoError(t, err)
	agentUserID := createResp.Msg.Profile.User.UserId

	// Set commands.
	commands := &sharedv1.AgentCommandList{
		Items: []*sharedv1.AgentCommandInfo{
			{Command: "/search", Description: "Search the web"},
			{Command: "/translate", Description: "Translate text"},
			{Command: "/summarize", Description: "Summarize text"},
		},
	}
	_, err = env.Agent.SetAgentConfig(ctx, WithAuth(userToken, &apiv1.SetAgentConfigRequest{
		AgentUserId: agentUserID,
		Commands:    commands,
	}))
	require.NoError(t, err)

	// Verify via GetMyAgent.
	getResp, err := env.Agent.GetMyAgent(ctx, WithAuth(userToken, &apiv1.GetMyAgentRequest{AgentUserId: agentUserID}))
	require.NoError(t, err)
	require.Len(t, getResp.Msg.Profile.Commands, 3, "should have 3 commands")
	assert.Equal(t, "/search", getResp.Msg.Profile.Commands[0].Command)
	assert.Equal(t, "/translate", getResp.Msg.Profile.Commands[1].Command)
	assert.Equal(t, "/summarize", getResp.Msg.Profile.Commands[2].Command)
}

// TestAgent_SelfConfiguration exercises both presence semantics and the
// distinction between the creator's identity and the agent's own identity.
func TestAgent_SelfConfiguration(t *testing.T) {
	ctx := context.Background()
	_, owner := env.RegisterUser(t)
	makeAgent := func() *apiv1.CreateAgentResponse {
		t.Helper()
		resp, err := env.Agent.CreateAgent(ctx, WithAuth(owner, &apiv1.CreateAgentRequest{
			Username: fmt.Sprintf("self_%d", rand.Int64N(999999999)+1), //nolint:gosec
			Name:     "Commands",
		}))
		require.NoError(t, err)
		return resp.Msg
	}
	a, b := makeAgent(), makeAgent()
	read := func(agent *apiv1.CreateAgentResponse) *apiv1.GetMyAgentResponse {
		t.Helper()
		resp, err := env.Agent.GetMyAgent(ctx, WithAuth(owner, &apiv1.GetMyAgentRequest{AgentUserId: agent.Profile.User.UserId}))
		require.NoError(t, err)
		return resp.Msg
	}
	mode := sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBSOCKET
	change := &apiv1.UpdateAgentSelfConfigRequest{
		Commands:     &sharedv1.AgentCommandList{Items: []*sharedv1.AgentCommandInfo{{Command: "/help", Description: "Show help"}}},
		DeliveryMode: &mode,
	}
	_, err := env.Agent.UpdateAgentSelfConfig(ctx, WithAuth(owner, change))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodePermissionDenied)
	require.Empty(t, read(a).Profile.Commands)

	_, err = env.Agent.UpdateAgentSelfConfig(ctx, withAgentAuth(a.Token, change))
	require.NoError(t, err)
	_, err = env.Agent.UpdateAgentSelfConfig(ctx, withAgentAuth(a.Token, &apiv1.UpdateAgentSelfConfigRequest{}))
	require.NoError(t, err)
	profile := read(a).Profile
	require.Len(t, profile.Commands, 1)
	assert.Equal(t, "/help", profile.Commands[0].Command)
	assert.Equal(t, "Show help", profile.Commands[0].Description)
	assert.Equal(t, mode, profile.DeliveryMode)
	other := read(b).Profile
	assert.Empty(t, other.Commands)
	assert.Equal(t, b.Profile.DeliveryMode, other.DeliveryMode)

	_, err = env.Agent.UpdateAgentSelfConfig(ctx, withAgentAuth(a.Token, &apiv1.UpdateAgentSelfConfigRequest{
		Commands: &sharedv1.AgentCommandList{},
	}))
	require.NoError(t, err)
	profile = read(a).Profile
	assert.Empty(t, profile.Commands)
	assert.Equal(t, mode, profile.DeliveryMode)
}
