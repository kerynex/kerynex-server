//go:build e2e

package e2etest

import (
	"context"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"connectrpc.com/connect"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAgent_Webhook_EditMessageEvent verifies that when a user edits
// a message in a conversation with an agent, the agent receives a
// MESSAGE webhook event with the edited content.
func TestAgent_Webhook_EditMessageEvent(t *testing.T) {
	ctx := context.Background()
	agent := setupTestAgent(t)

	time.Sleep(500 * time.Millisecond)
	agent.ws.DrainUpdates()
	agent.webhook.drainEvents()

	// User sends a message.
	sendResp, err := env.Message.SendMessage(ctx, WithAuth(agent.userToken, &apiv1.SendMessageRequest{
		ConversationId: agent.convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "original"}}},
	}))
	require.NoError(t, err)
	shareTest(t, agent.userToken, agent.convID, sendResp.Msg.MessageId, agent.agentUserID, false)

	// Wait for MESSAGE webhook.
	agent.webhook.waitForEventType(t, 15*time.Second, agentMessage(agent.convID, sendResp.Msg.MessageId, sharedv1.MessageType_MESSAGE_TYPE_TEXT, false))
	time.Sleep(500 * time.Millisecond)

	// User edits the message.
	_, err = env.Message.EditMessage(ctx, WithAuth(agent.userToken, &apiv1.EditMessageRequest{
		ConversationId: agent.convID, MessageId: sendResp.Msg.MessageId,
		NewBody: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "edited"}}},
	}))
	require.NoError(t, err)
	shareTest(t, agent.userToken, agent.convID, sendResp.Msg.MessageId, agent.agentUserID, true)

	// Agent should receive another MESSAGE webhook with edited content.
	evt := agent.webhook.waitForEventType(t, 15*time.Second, agentMessage(agent.convID, sendResp.Msg.MessageId, sharedv1.MessageType_MESSAGE_TYPE_TEXT, true))
	msg := evt.GetSnUpdate().GetMessageEnvelope()
	require.NotNil(t, msg)
	assert.Equal(t, "edited", extractText(msg.Body))
	assert.True(t, msg.Edited)
}

// TestAgent_Webhook_RecallMessageEvent verifies that when a user recalls
// a message, the agent receives a MESSAGE webhook with RECALLED type.
func TestAgent_Webhook_RecallMessageEvent(t *testing.T) {
	ctx := context.Background()
	agent := setupTestAgent(t)

	time.Sleep(500 * time.Millisecond)
	agent.ws.DrainUpdates()
	agent.webhook.drainEvents()

	// User sends a message.
	sendResp, err := env.Message.SendMessage(ctx, WithAuth(agent.userToken, &apiv1.SendMessageRequest{
		ConversationId: agent.convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "to recall"}}},
	}))
	require.NoError(t, err)
	shareTest(t, agent.userToken, agent.convID, sendResp.Msg.MessageId, agent.agentUserID, false)

	// Wait for initial MESSAGE webhook.
	agent.webhook.waitForEventType(t, 15*time.Second, agentMessage(agent.convID, sendResp.Msg.MessageId, sharedv1.MessageType_MESSAGE_TYPE_TEXT, false))
	time.Sleep(500 * time.Millisecond)

	// User recalls the message.
	_, err = env.Message.RecallMessage(ctx, WithAuth(agent.userToken, &apiv1.RecallMessageRequest{
		ConversationId: agent.convID, MessageId: sendResp.Msg.MessageId,
	}))
	require.NoError(t, err)

	// Agent should receive MESSAGE webhook with RECALLED type.
	evt := agent.webhook.waitForEventType(t, 15*time.Second, agentMessage(agent.convID, sendResp.Msg.MessageId, sharedv1.MessageType_MESSAGE_TYPE_RECALLED, false))
	msg := evt.GetSnUpdate().GetMessageEnvelope()
	require.NotNil(t, msg)
	assert.Equal(t, sharedv1.MessageType_MESSAGE_TYPE_RECALLED, msg.Body.Type)
}

// TestAgent_Webhook_ContactAddedEvent verifies that when a user adds
// an agent as contact, the agent receives CONTACT_ADDED webhook event.
func TestAgent_Webhook_ContactAddedEvent(t *testing.T) {
	ctx := context.Background()
	agent := setupTestAgent(t)

	// Set agent visibility to PUBLIC so other users can add it.
	vis := sharedv1.AgentVisibility_AGENT_VISIBILITY_PUBLIC
	_, err := env.Agent.SetAgentConfig(ctx, WithAuth(agent.userToken, &apiv1.SetAgentConfigRequest{
		AgentUserId: agent.agentUserID,
		Visibility:  &vis,
	}))
	require.NoError(t, err)

	time.Sleep(500 * time.Millisecond)
	agent.webhook.drainEvents()

	// Register a new user and have them add the agent.
	_, newUserToken := env.RegisterUser(t)
	_, err = env.Contact.AddContact(ctx, WithAuth(newUserToken, &apiv1.AddContactRequest{
		TargetUserId: agent.agentUserID,
	}))
	require.NoError(t, err)

	// Agent should receive CONTACT_ADDED webhook event.
	evt := agent.webhook.waitForEventType(t, 15*time.Second, isContactAddedUpdate)
	require.NotNil(t, evt)
	assert.NotNil(t, evt.GetSnUpdate().GetContactAdded())
}

// TestAgent_Webhook_GroupRemovedEvent verifies that when an agent is
// removed from a group, it receives REMOVED_FROM_GROUP webhook event.
func TestAgent_Webhook_GroupRemovedEvent(t *testing.T) {
	ctx := context.Background()
	agent := setupTestAgent(t)

	// Create a group and add the agent.
	userIDB, _ := env.RegisterUser(t)
	userIDC, _ := env.RegisterUser(t)
	createResp, err := env.Group.CreateGroup(ctx, WithAuth(agent.userToken, &apiv1.CreateGroupRequest{
		Name: "Agent Remove Test", MemberIds: []int32{userIDB, userIDC},
	}))
	require.NoError(t, err)
	groupID := createResp.Msg.Group.GroupId

	_, err = env.Group.InviteMembers(ctx, WithAuth(agent.userToken, &apiv1.InviteMembersRequest{
		GroupId: groupID, MemberIds: []int32{agent.agentUserID},
	}))
	require.NoError(t, err)

	agent.webhook.waitForEventType(t, 15*time.Second, agentJoined(groupID, agent.agentUserID))

	// Remove agent from group.
	_, err = env.Group.RemoveMember(ctx, WithAuth(agent.userToken, &apiv1.RemoveMemberRequest{
		GroupId: groupID, TargetId: agent.agentUserID,
	}))
	require.NoError(t, err)

	// Agent should receive REMOVED_FROM_GROUP webhook event.
	evt := agent.webhook.waitForEventType(t, 15*time.Second, isRemovedFromGroupUpdate)
	require.NotNil(t, evt)
	event := evt.GetSnUpdate().GetRemovedFromGroup()
	require.NotNil(t, event)
	assert.Equal(t, groupID, event.GroupId)
	assert.Equal(t, agent.userID, event.OperatorId)
}

// TestAgent_Webhook_GroupDissolvedEvent verifies that when a group
// containing an agent is dissolved, the agent receives GROUP_DISSOLVED.
func TestAgent_Webhook_GroupDissolvedEvent(t *testing.T) {
	ctx := context.Background()
	agent := setupTestAgent(t)

	userIDB, _ := env.RegisterUser(t)
	userIDC, _ := env.RegisterUser(t)
	createResp, err := env.Group.CreateGroup(ctx, WithAuth(agent.userToken, &apiv1.CreateGroupRequest{
		Name: "Agent Dissolve Test", MemberIds: []int32{userIDB, userIDC},
	}))
	require.NoError(t, err)
	groupID := createResp.Msg.Group.GroupId

	_, err = env.Group.InviteMembers(ctx, WithAuth(agent.userToken, &apiv1.InviteMembersRequest{
		GroupId: groupID, MemberIds: []int32{agent.agentUserID},
	}))
	require.NoError(t, err)

	agent.webhook.waitForEventType(t, 15*time.Second, agentJoined(groupID, agent.agentUserID))

	// Dissolve group.
	_, err = env.Group.DissolveGroup(ctx, WithAuth(agent.userToken, &apiv1.DissolveGroupRequest{GroupId: groupID}))
	require.NoError(t, err)

	// Agent should receive GROUP_DISSOLVED webhook event.
	evt := agent.webhook.waitForEventType(t, 15*time.Second, isGroupDissolvedUpdate)
	require.NotNil(t, evt)
	event := evt.GetSnUpdate().GetGroupDissolved()
	require.NotNil(t, event)
	assert.Equal(t, groupID, event.GroupId)
	assert.Equal(t, agent.userID, event.OperatorId)
}

// TestAgent_Webhook_GroupMessageEvent verifies that an agent in a group
// receives MESSAGE webhook events for group messages.
func TestAgent_Webhook_GroupMessageEvent(t *testing.T) {
	ctx := context.Background()
	agent := setupTestAgent(t)

	userIDB, tokenB := env.RegisterUser(t)
	userIDC, _ := env.RegisterUser(t)
	createResp, err := env.Group.CreateGroup(ctx, WithAuth(agent.userToken, &apiv1.CreateGroupRequest{
		Name: "Agent Group Msg Test", MemberIds: []int32{userIDB, userIDC},
	}))
	require.NoError(t, err)
	groupID := createResp.Msg.Group.GroupId

	_, err = env.Group.InviteMembers(ctx, WithAuth(agent.userToken, &apiv1.InviteMembersRequest{
		GroupId: groupID, MemberIds: []int32{agent.agentUserID},
	}))
	require.NoError(t, err)

	agent.webhook.waitForEventType(t, 15*time.Second, agentJoined(groupID, agent.agentUserID))

	// B sends a message to the group.
	convID := int64(groupID)
	sharedMsg, err := env.Message.SendMessage(ctx, WithAuth(tokenB, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "hello agent in group"}}},
	}))
	require.NoError(t, err)
	shareTest(t, tokenB, convID, sharedMsg.Msg.MessageId, agent.agentUserID, false)

	// Agent should receive the group message via webhook.
	evt := agent.webhook.waitForEventType(t, 15*time.Second, func(u *apiv1.Update) bool {
		envelope := u.GetSnUpdate().GetMessageEnvelope()
		return envelope.GetConversationId() == convID && envelope.GetSenderId() == userIDB
	})
	msg := evt.GetSnUpdate().GetMessageEnvelope()
	require.NotNil(t, msg)
	assert.Equal(t, "hello agent in group", extractText(msg.Body))
	_, err = env.Group.LeaveGroup(ctx, WithAuth(tokenB, &apiv1.LeaveGroupRequest{GroupId: groupID}))
	require.NoError(t, err)
	_, err = env.Message.GetMessage(ctx, WithAuth(agent.token, &apiv1.GetMessageRequest{ConversationId: convID, MessageId: sharedMsg.Msg.MessageId}))
	require.Error(t, err)
	grants, err := env.Safety.ListAgentGrants(ctx, WithAuth(tokenB, &apiv1.ListAgentGrantsRequest{}))
	require.NoError(t, err)
	require.Empty(t, grants.Msg.Grants)
}

// TestAgent_SelfManagement tests GetMyAgent, SetAgentConfig,
// RegenerateAgentToken, and DeleteMyAgent using developer management RPCs.
func TestAgent_SelfManagement(t *testing.T) {
	ctx := context.Background()
	agent := setupTestAgent(t)

	// GetMyAgent.
	getResp, err := env.Agent.GetMyAgent(ctx, WithAuth(agent.userToken, &apiv1.GetMyAgentRequest{AgentUserId: agent.agentUserID}))
	require.NoError(t, err)
	assert.Equal(t, agent.agentUserID, getResp.Msg.Profile.User.UserId)

	// SetAgentConfig — update visibility.
	vis := sharedv1.AgentVisibility_AGENT_VISIBILITY_PUBLIC
	_, err = env.Agent.SetAgentConfig(ctx, WithAuth(agent.userToken, &apiv1.SetAgentConfigRequest{
		AgentUserId: agent.agentUserID,
		Visibility:  &vis,
	}))
	require.NoError(t, err)

	// Verify update via GetMyAgent.
	getResp2, err := env.Agent.GetMyAgent(ctx, WithAuth(agent.userToken, &apiv1.GetMyAgentRequest{AgentUserId: agent.agentUserID}))
	require.NoError(t, err)
	assert.Equal(t, sharedv1.AgentVisibility_AGENT_VISIBILITY_PUBLIC, getResp2.Msg.Profile.Visibility)

	// RegenerateAgentToken — get new token.
	revokeResp, err := env.Agent.RegenerateAgentToken(ctx, WithAuth(agent.userToken, &apiv1.RegenerateAgentTokenRequest{AgentUserId: agent.agentUserID}))
	require.NoError(t, err)
	newToken := revokeResp.Msg.Token
	assert.NotEmpty(t, newToken)
	assert.NotEqual(t, agent.token, newToken)

	// Old agent token should be invalid (try sending a message with it).
	msgClient := env.Message
	_, err = msgClient.SendMessage(ctx, withAgentAuth(agent.token, &apiv1.SendMessageRequest{
		ConversationId:  agent.convID,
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
		ConversationId:  agent.convID,
		ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{
			Type:    sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "new token works"}},
		},
	}))
	require.NoError(t, err)
}

// TestAgent_DeleteSelfAndStatusPush tests DeleteMyAgent and verifies
// that users who added the agent receive AgentStatusChangedEvent.
func TestAgent_DeleteSelfAndStatusPush(t *testing.T) {
	ctx := context.Background()
	agent := setupTestAgent(t)

	// Set agent visibility to PUBLIC so other users can add it.
	vis := sharedv1.AgentVisibility_AGENT_VISIBILITY_PUBLIC
	_, err := env.Agent.SetAgentConfig(ctx, WithAuth(agent.userToken, &apiv1.SetAgentConfigRequest{
		AgentUserId: agent.agentUserID,
		Visibility:  &vis,
	}))
	require.NoError(t, err)

	// Register another user and have them add the agent.
	newUserID, newUserToken := env.RegisterUser(t)
	_, err = env.Contact.AddContact(ctx, WithAuth(newUserToken, &apiv1.AddContactRequest{
		TargetUserId: agent.agentUserID,
	}))
	require.NoError(t, err)

	// Connect new user to WS.
	wsNew := ConnectWS(t, env.GatewayWSURL, newUserToken, fmt.Sprintf("e2e-del-%d", newUserID))
	time.Sleep(500 * time.Millisecond)
	wsNew.DrainUpdates()
	agent.ws.DrainUpdates()

	// Delete the agent using developer management RPC.
	_, err = env.Agent.DeleteMyAgent(ctx, WithAuth(agent.userToken, &apiv1.DeleteMyAgentRequest{AgentUserId: agent.agentUserID}))
	require.NoError(t, err)

	// Both the creator and the new user should receive AgentStatusChangedEvent.
	for _, ws := range []*WSClient{agent.ws, wsNew} {
		ws.WaitForSnUpdate(15*time.Second, func(sn *sharedv1.SnUpdate) bool {
			evt := sn.GetAgentStatusChanged()
			return evt != nil && evt.AgentUserId == agent.agentUserID
		})
	}

	// Agent token should be invalid after deletion.
	msgClient := env.Message
	_, err = msgClient.SendMessage(ctx, withAgentAuth(agent.token, &apiv1.SendMessageRequest{
		ConversationId:  agent.convID,
		ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{
			Type:    sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "should fail"}},
		},
	}))
	require.Error(t, err)
}
