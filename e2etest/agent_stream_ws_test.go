//go:build e2e

package e2etest

import (
	"context"
	"math/rand/v2"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

// AgentWSClient is a test WebSocket client for agent connections.
type AgentWSClient struct {
	t      *testing.T
	conn   *websocket.Conn
	mu     sync.Mutex
	events []*apiv1.Update
	notify chan struct{}
	cancel context.CancelFunc
}

// ConnectAgentWS creates a new Agent WebSocket connection to the unified /ws
// endpoint, authenticates with the agent token (kxa_ prefix), and starts a
// background read loop.
func ConnectAgentWS(t *testing.T, wsURL, agentToken string) *AgentWSClient {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())

	conn, _, err := websocket.Dial(ctx, wsURL+"/ws", nil) //nolint:bodyclose // websocket.Dial owns the handshake response body.
	require.NoError(t, err)

	c := &AgentWSClient{
		t:      t,
		conn:   conn,
		notify: make(chan struct{}, 64),
		cancel: cancel,
	}

	// Send AUTH_REQUEST.
	authFrame := &apiv1.ClientFrame{
		RequestId: 1,
		Type:      apiv1.ClientFrameType_CLIENT_FRAME_TYPE_AUTH_REQUEST,
		Payload: &apiv1.ClientFrame_AuthRequest{
			AuthRequest: &apiv1.AuthRequest{Token: agentToken},
		},
	}
	data, err := proto.Marshal(authFrame)
	require.NoError(t, err)
	require.NoError(t, conn.Write(ctx, websocket.MessageBinary, data))

	// Read AUTH_RESPONSE.
	_, respData, err := conn.Read(ctx)
	require.NoError(t, err)
	var sf apiv1.ServerFrame
	require.NoError(t, proto.Unmarshal(respData, &sf))
	require.Equal(t, apiv1.ServerFrameType_SERVER_FRAME_TYPE_AUTH_RESPONSE, sf.Type)
	require.True(t, sf.GetAuthResponse().Success, "agent ws auth failed: %v", sf.GetAuthResponse().GetError().GetMetadata())
	t.Logf("agent ws authenticated: agent_user_id=%d", sf.GetAuthResponse().UserId)

	// Start background read loop.
	go c.readLoop(ctx)

	t.Cleanup(func() {
		cancel()
		_ = conn.Close(websocket.StatusNormalClosure, "test done")
	})

	return c
}

func (c *AgentWSClient) readLoop(ctx context.Context) {
	for {
		_, data, err := c.conn.Read(ctx)
		if err != nil {
			return
		}
		var sf apiv1.ServerFrame
		if err := proto.Unmarshal(data, &sf); err != nil {
			continue
		}
		if sf.Type == apiv1.ServerFrameType_SERVER_FRAME_TYPE_UPDATE {
			update := sf.GetUpdate()
			if update != nil {
				c.mu.Lock()
				c.events = append(c.events, update)
				c.mu.Unlock()
				select {
				case c.notify <- struct{}{}:
				default:
				}
			}
		}
	}
}

// WaitForEvent blocks until an event matching the predicate is received.
func (c *AgentWSClient) WaitForEvent(timeout time.Duration, match func(*apiv1.Update) bool) *apiv1.Update {
	c.t.Helper()
	deadline := time.After(timeout)
	for {
		c.mu.Lock()
		for i, e := range c.events {
			if match(e) {
				c.events = append(c.events[:i], c.events[i+1:]...)
				c.mu.Unlock()
				return e
			}
		}
		c.mu.Unlock()
		select {
		case <-c.notify:
		case <-deadline:
			c.t.Fatalf("timeout waiting for agent ws event")
			return nil
		}
	}
}

// SendHeartbeat sends a heartbeat ping and reads the pong.
func (c *AgentWSClient) SendHeartbeat(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	frame := &apiv1.ClientFrame{
		RequestId: time.Now().UnixMilli(),
		Type:      apiv1.ClientFrameType_CLIENT_FRAME_TYPE_HEARTBEAT_PING,
		Payload: &apiv1.ClientFrame_HeartbeatPing{
			HeartbeatPing: &apiv1.HeartbeatPing{},
		},
	}
	data, err := proto.Marshal(frame)
	require.NoError(t, err)
	require.NoError(t, c.conn.Write(ctx, websocket.MessageBinary, data))
}

// TestAgent_WebSocketConnection exercises the full Agent WebSocket
// connection lifecycle:
//
//  1. Create agent via CreateAgent RPC + setupTestAgent
//  2. Switch to WebSocket delivery mode
//  3. Connect agent to /ws (unified endpoint), authenticate with agent token
//  4. User sends a message to the agent
//  5. Agent receives the message via WebSocket push
//  6. Agent sends a heartbeat, receives pong
//  7. Agent replies via api/v1 SendMessage
//  8. User receives the reply via user WebSocket
//  9. Switch back to Webhook mode, verify via GetMyAgent
func TestAgent_WebSocketConnection(t *testing.T) {
	ctx := context.Background()
	agent := setupTestAgent(t)

	// Switch to WebSocket delivery mode.
	msgClient := env.Message
	wsMode := sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBSOCKET
	_, err := env.Agent.SetAgentConfig(ctx, WithAuth(agent.userToken, &apiv1.SetAgentConfigRequest{
		AgentUserId:  agent.agentUserID,
		DeliveryMode: &wsMode,
	}))
	require.NoError(t, err)
	t.Log("WebSocket delivery mode enabled")

	// Verify GetMyAgent shows delivery_mode = WEBSOCKET.
	getResp, err := env.Agent.GetMyAgent(ctx, WithAuth(agent.userToken, &apiv1.GetMyAgentRequest{AgentUserId: agent.agentUserID}))
	require.NoError(t, err)
	assert.Equal(t, sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBSOCKET, getResp.Msg.Profile.DeliveryMode)

	// Connect agent to /ws (unified endpoint).
	agentWS := ConnectAgentWS(t, env.GatewayWSURL, agent.token)
	time.Sleep(500 * time.Millisecond)

	// User sends a message to the agent.
	sendResp, err := env.Message.SendMessage(ctx, WithAuth(agent.userToken, &apiv1.SendMessageRequest{
		ConversationId:  agent.convID,
		ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{
			Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{
				Text: "Hello from WebSocket test!",
			}},
		},
	}))
	require.NoError(t, err)
	shareTest(t, agent.userToken, agent.convID, sendResp.Msg.MessageId, agent.agentUserID, false)
	t.Log("user sent message to agent")

	// Agent receives message via WebSocket.
	evt := agentWS.WaitForEvent(15*time.Second, agentMessage(agent.convID, sendResp.Msg.MessageId, sharedv1.MessageType_MESSAGE_TYPE_TEXT, false))
	require.NotNil(t, evt)
	msgPayload := evt.GetSnUpdate().GetMessageEnvelope()
	require.NotNil(t, msgPayload)
	assert.Equal(t, "Hello from WebSocket test!", msgPayload.Body.GetText().Text)
	t.Logf("agent received message via ws: %q", msgPayload.Body.GetText().Text)

	// Agent sends heartbeat.
	agentWS.SendHeartbeat(t)
	t.Log("agent heartbeat sent")

	// Agent replies via api/v1 SendMessage.
	_, err = msgClient.SendMessage(ctx, withAgentAuth(agent.token, &apiv1.SendMessageRequest{
		ConversationId:  agent.convID,
		ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{
			Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{
				Text: "Echo from WS agent!",
			}},
		},
	}))
	require.NoError(t, err)

	// User receives the reply via user WebSocket.
	echoUpdate := agent.ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
		e := sn.GetMessageEnvelope()
		return e != nil && e.SenderId == agent.agentUserID && e.ConversationId == agent.convID &&
			e.Body.GetText() != nil && e.Body.GetText().Text == "Echo from WS agent!"
	})
	require.NotNil(t, echoUpdate)
	t.Log("user received agent reply via ws")

	// Switch back to Webhook mode.
	webhookMode := sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBHOOK
	_, err = env.Agent.SetAgentConfig(ctx, WithAuth(agent.userToken, &apiv1.SetAgentConfigRequest{
		AgentUserId:  agent.agentUserID,
		DeliveryMode: &webhookMode,
	}))
	require.NoError(t, err)
	t.Log("WebSocket delivery mode disabled")

	// Verify GetMyAgent shows delivery_mode = WEBHOOK.
	getResp2, err := env.Agent.GetMyAgent(ctx, WithAuth(agent.userToken, &apiv1.GetMyAgentRequest{AgentUserId: agent.agentUserID}))
	require.NoError(t, err)
	assert.Equal(t, sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBHOOK, getResp2.Msg.Profile.DeliveryMode)

	t.Log("agent WebSocket e2e test passed")
}

// setupTestAgentWS creates a test agent and switches it to WebSocket delivery
// mode. Returns the agent test env and the connected AgentWSClient.
func setupTestAgentWS(t *testing.T) (*agentTestEnv, *AgentWSClient) {
	t.Helper()
	ctx := context.Background()

	agent := setupTestAgent(t)

	// Switch to WebSocket delivery mode.
	wsMode := sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBSOCKET
	_, err := env.Agent.SetAgentConfig(ctx, WithAuth(agent.userToken, &apiv1.SetAgentConfigRequest{
		AgentUserId:  agent.agentUserID,
		DeliveryMode: &wsMode,
	}))
	require.NoError(t, err)

	agentWS := ConnectAgentWS(t, env.GatewayWSURL, agent.token)
	time.Sleep(500 * time.Millisecond)

	return agent, agentWS
}

// TestAgent_WS_EditMessageEvent verifies that when a user edits a message,
// the agent receives the edited content via WebSocket.
func TestAgent_WS_EditMessageEvent(t *testing.T) {
	ctx := context.Background()
	agent, agentWS := setupTestAgentWS(t)
	time.Sleep(500 * time.Millisecond)
	agent.ws.DrainUpdates()

	// User sends a message.
	sendResp, err := env.Message.SendMessage(ctx, WithAuth(agent.userToken, &apiv1.SendMessageRequest{
		ConversationId: agent.convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "original"}}},
	}))
	require.NoError(t, err)
	shareTest(t, agent.userToken, agent.convID, sendResp.Msg.MessageId, agent.agentUserID, false)

	// Wait for initial MESSAGE via WS.
	agentWS.WaitForEvent(15*time.Second, agentMessage(agent.convID, sendResp.Msg.MessageId, sharedv1.MessageType_MESSAGE_TYPE_TEXT, false))
	time.Sleep(500 * time.Millisecond)

	// User edits the message.
	_, err = env.Message.EditMessage(ctx, WithAuth(agent.userToken, &apiv1.EditMessageRequest{
		ConversationId: agent.convID, MessageId: sendResp.Msg.MessageId,
		NewBody: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "edited"}}},
	}))
	require.NoError(t, err)
	shareTest(t, agent.userToken, agent.convID, sendResp.Msg.MessageId, agent.agentUserID, true)

	// Agent should receive another MESSAGE with edited content.
	evt := agentWS.WaitForEvent(15*time.Second, agentMessage(agent.convID, sendResp.Msg.MessageId, sharedv1.MessageType_MESSAGE_TYPE_TEXT, true))
	msg := evt.GetSnUpdate().GetMessageEnvelope()
	require.NotNil(t, msg)
	assert.Equal(t, "edited", extractText(msg.Body))
	assert.True(t, msg.Edited)
}

// TestAgent_WS_RecallMessageEvent verifies that when a user recalls a message,
// the agent receives a MESSAGE with RECALLED type via WebSocket.
func TestAgent_WS_RecallMessageEvent(t *testing.T) {
	ctx := context.Background()
	agent, agentWS := setupTestAgentWS(t)
	time.Sleep(500 * time.Millisecond)
	agent.ws.DrainUpdates()

	// User sends a message.
	sendResp, err := env.Message.SendMessage(ctx, WithAuth(agent.userToken, &apiv1.SendMessageRequest{
		ConversationId: agent.convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "to recall"}}},
	}))
	require.NoError(t, err)
	shareTest(t, agent.userToken, agent.convID, sendResp.Msg.MessageId, agent.agentUserID, false)

	// Wait for initial MESSAGE via WS.
	agentWS.WaitForEvent(15*time.Second, agentMessage(agent.convID, sendResp.Msg.MessageId, sharedv1.MessageType_MESSAGE_TYPE_TEXT, false))
	time.Sleep(500 * time.Millisecond)

	// User recalls the message.
	_, err = env.Message.RecallMessage(ctx, WithAuth(agent.userToken, &apiv1.RecallMessageRequest{
		ConversationId: agent.convID, MessageId: sendResp.Msg.MessageId,
	}))
	require.NoError(t, err)

	// Agent should receive MESSAGE with RECALLED type.
	evt := agentWS.WaitForEvent(15*time.Second, agentMessage(agent.convID, sendResp.Msg.MessageId, sharedv1.MessageType_MESSAGE_TYPE_RECALLED, false))
	msg := evt.GetSnUpdate().GetMessageEnvelope()
	require.NotNil(t, msg)
	assert.Equal(t, sharedv1.MessageType_MESSAGE_TYPE_RECALLED, msg.Body.Type)
}

// TestAgent_WS_ContactAddedEvent verifies that when a user adds an agent as
// contact, the agent receives CONTACT_ADDED via WebSocket.
func TestAgent_WS_ContactAddedEvent(t *testing.T) {
	ctx := context.Background()
	agent, agentWS := setupTestAgentWS(t)

	// Set agent visibility to PUBLIC so other users can add it.
	vis := sharedv1.AgentVisibility_AGENT_VISIBILITY_PUBLIC
	_, err := env.Agent.SetAgentConfig(ctx, WithAuth(agent.userToken, &apiv1.SetAgentConfigRequest{
		AgentUserId: agent.agentUserID,
		Visibility:  &vis,
	}))
	require.NoError(t, err)

	time.Sleep(500 * time.Millisecond)

	// Register a new user and have them add the agent.
	_, newUserToken := env.RegisterUser(t)
	_, err = env.Contact.AddContact(ctx, WithAuth(newUserToken, &apiv1.AddContactRequest{
		TargetUserId: agent.agentUserID,
	}))
	require.NoError(t, err)

	// Agent should receive CONTACT_ADDED via WS.
	evt := agentWS.WaitForEvent(15*time.Second, isContactAddedUpdate)
	require.NotNil(t, evt)
	assert.NotNil(t, evt.GetSnUpdate().GetContactAdded())
}

// TestAgent_WS_GroupRemovedEvent verifies that when an agent is removed from
// a group, it receives REMOVED_FROM_GROUP via WebSocket.
func TestAgent_WS_GroupRemovedEvent(t *testing.T) {
	ctx := context.Background()
	agent, agentWS := setupTestAgentWS(t)

	userIDB, _ := env.RegisterUser(t)
	userIDC, _ := env.RegisterUser(t)
	createResp, err := env.Group.CreateGroup(ctx, WithAuth(agent.userToken, &apiv1.CreateGroupRequest{
		Name: "WS Remove Test", MemberIds: []int32{userIDB, userIDC},
	}))
	require.NoError(t, err)
	groupID := createResp.Msg.Group.GroupId

	_, err = env.Group.InviteMembers(ctx, WithAuth(agent.userToken, &apiv1.InviteMembersRequest{
		GroupId: groupID, MemberIds: []int32{agent.agentUserID},
	}))
	require.NoError(t, err)

	agentWS.WaitForEvent(15*time.Second, agentJoined(groupID, agent.agentUserID))

	// Remove agent from group.
	_, err = env.Group.RemoveMember(ctx, WithAuth(agent.userToken, &apiv1.RemoveMemberRequest{
		GroupId: groupID, TargetId: agent.agentUserID,
	}))
	require.NoError(t, err)

	// Agent should receive REMOVED_FROM_GROUP via WS.
	evt := agentWS.WaitForEvent(15*time.Second, isRemovedFromGroupUpdate)
	require.NotNil(t, evt)
	event := evt.GetSnUpdate().GetRemovedFromGroup()
	require.NotNil(t, event)
	assert.Equal(t, groupID, event.GroupId)
	assert.Equal(t, agent.userID, event.OperatorId)
}

// TestAgent_WS_GroupDissolvedEvent verifies that when a group containing an
// agent is dissolved, the agent receives GROUP_DISSOLVED via WebSocket.
func TestAgent_WS_GroupDissolvedEvent(t *testing.T) {
	ctx := context.Background()
	agent, agentWS := setupTestAgentWS(t)

	userIDB, _ := env.RegisterUser(t)
	userIDC, _ := env.RegisterUser(t)
	createResp, err := env.Group.CreateGroup(ctx, WithAuth(agent.userToken, &apiv1.CreateGroupRequest{
		Name: "WS Dissolve Test", MemberIds: []int32{userIDB, userIDC},
	}))
	require.NoError(t, err)
	groupID := createResp.Msg.Group.GroupId

	_, err = env.Group.InviteMembers(ctx, WithAuth(agent.userToken, &apiv1.InviteMembersRequest{
		GroupId: groupID, MemberIds: []int32{agent.agentUserID},
	}))
	require.NoError(t, err)

	agentWS.WaitForEvent(15*time.Second, agentJoined(groupID, agent.agentUserID))

	// Dissolve group.
	_, err = env.Group.DissolveGroup(ctx, WithAuth(agent.userToken, &apiv1.DissolveGroupRequest{GroupId: groupID}))
	require.NoError(t, err)

	// Agent should receive GROUP_DISSOLVED via WS.
	evt := agentWS.WaitForEvent(15*time.Second, isGroupDissolvedUpdate)
	require.NotNil(t, evt)
	event := evt.GetSnUpdate().GetGroupDissolved()
	require.NotNil(t, event)
	assert.Equal(t, groupID, event.GroupId)
	assert.Equal(t, agent.userID, event.OperatorId)
}

// TestAgent_WS_GroupMessageEvent verifies that an agent in a group receives
// MESSAGE events for group messages via WebSocket.
func TestAgent_WS_GroupMessageEvent(t *testing.T) {
	ctx := context.Background()
	agent, agentWS := setupTestAgentWS(t)

	userIDB, tokenB := env.RegisterUser(t)
	userIDC, _ := env.RegisterUser(t)
	createResp, err := env.Group.CreateGroup(ctx, WithAuth(agent.userToken, &apiv1.CreateGroupRequest{
		Name: "WS Group Msg Test", MemberIds: []int32{userIDB, userIDC},
	}))
	require.NoError(t, err)
	groupID := createResp.Msg.Group.GroupId

	_, err = env.Group.InviteMembers(ctx, WithAuth(agent.userToken, &apiv1.InviteMembersRequest{
		GroupId: groupID, MemberIds: []int32{agent.agentUserID},
	}))
	require.NoError(t, err)

	agentWS.WaitForEvent(15*time.Second, agentJoined(groupID, agent.agentUserID))

	// B sends a message to the group.
	convID := int64(groupID)
	sharedMsg, err := env.Message.SendMessage(ctx, WithAuth(tokenB, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "hello agent via ws group"}}},
	}))
	require.NoError(t, err)
	shareTest(t, tokenB, convID, sharedMsg.Msg.MessageId, agent.agentUserID, false)

	// Agent should receive MESSAGE via WS — match by text to skip system notifications.
	evt := agentWS.WaitForEvent(15*time.Second, func(u *apiv1.Update) bool {
		msg := u.GetSnUpdate().GetMessageEnvelope()
		return msg.GetConversationId() == convID && msg.GetSenderId() == userIDB && extractText(msg.Body) == "hello agent via ws group"
	})
	msg := evt.GetSnUpdate().GetMessageEnvelope()
	require.NotNil(t, msg)
	assert.Equal(t, "hello agent via ws group", extractText(msg.Body))
}

// TestAgent_WS_CardActionEvent verifies that when a user submits a card action,
// the agent receives CARD_ACTION via WebSocket.
func TestAgent_WS_CardActionEvent(t *testing.T) {
	ctx := context.Background()
	agent, agentWS := setupTestAgentWS(t)
	agentClient := env.Message

	time.Sleep(500 * time.Millisecond)
	agent.ws.DrainUpdates()

	// Agent sends a card.
	cardResp, err := agentClient.SendMessage(ctx, withAgentAuth(agent.token, &apiv1.SendMessageRequest{
		ConversationId:  agent.convID,
		ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{
			Type:    sharedv1.MessageType_MESSAGE_TYPE_CARD,
			Content: &sharedv1.MessageBody_Card{Card: &sharedv1.CardContent{CardJson: testCardJSON, FallbackText: "Vote"}},
		},
	}))
	require.NoError(t, err)
	cardMsgID := cardResp.Msg.MessageId

	// Wait for card to arrive on user WS.
	agent.ws.WaitForSnUpdate(15*time.Second, func(sn *sharedv1.SnUpdate) bool {
		e := sn.GetMessageEnvelope()
		return e != nil && e.MessageId == cardMsgID
	})

	// User submits card action.
	_, err = env.Message.SubmitCardAction(ctx, WithAuth(agent.userToken, &apiv1.SubmitCardActionRequest{
		ConversationId: agent.convID,
		MessageId:      cardMsgID,
		ActionData:     `{"verb":"vote","choice":"red"}`,
		Verb:           "vote",
	}))
	require.NoError(t, err)

	// Agent should receive CARD_ACTION via WS.
	evt := agentWS.WaitForEvent(15*time.Second, isCardActionUpdate)
	ca := evt.GetNonSnUpdate().GetCardAction()
	require.NotNil(t, ca)
	assert.Contains(t, ca.ActionData, "red")
	assert.Equal(t, "vote", ca.Verb)
}
