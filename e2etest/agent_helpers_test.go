//go:build e2e

package e2etest

import (
	"context"
	"fmt"
	"testing"
	"time"

	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/require"
)

// agentTestEnv holds all state for an agent interaction test.
type agentTestEnv struct {
	userID      int32
	userToken   string
	agentUserID int32
	token       string
	secretKey   string
	convID      int64
	ws          *WSClient
	webhook     *testWebhookServer
}

// setupTestAgent creates a user, registers an agent via CreateAgent RPC,
// sets up a webhook server, and returns the fully wired test environment.
// The caller should configure webhook.onMessage / webhook.onCardAction
// before sending trigger messages.
func setupTestAgent(t *testing.T) *agentTestEnv {
	t.Helper()
	ctx := context.Background()

	userID, userToken := env.RegisterUser(t)

	// Connect WS.
	ws := ConnectWS(t, env.GatewayWSURL, userToken, fmt.Sprintf("e2e-agent-%d", userID))
	time.Sleep(300 * time.Millisecond)
	ws.DrainUpdates()

	// Create agent via CreateAgent RPC.
	agentUsername := fmt.Sprintf("e2e_bot_%d", userID)
	createResp, err := env.Agent.CreateAgent(ctx, WithAuth(userToken, &apiv1.CreateAgentRequest{
		Username:  agentUsername,
		Name:      "E2E Test Bot",
		Signature: "e2e test",
	}))
	require.NoError(t, err)
	agentToken := createResp.Msg.Token
	agentUserID := createResp.Msg.Profile.User.UserId
	agentSecretKey := createResp.Msg.SecretKey
	t.Logf("created agent via RPC: username=%s, user_id=%d", agentUsername, agentUserID)

	// Start webhook server.
	webhookSrv := newTestWebhookServer(t, agentSecretKey)
	t.Cleanup(webhookSrv.close)

	// Set webhook delivery mode via SetAgentConfig.
	webhookMode := sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBHOOK
	webhookURL := webhookSrv.externalURL()
	_, err = env.Agent.SetAgentConfig(ctx, WithAuth(userToken, &apiv1.SetAgentConfigRequest{
		AgentUserId:  agentUserID,
		DeliveryMode: &webhookMode,
		WebhookUrl:   &webhookURL,
	}))
	require.NoError(t, err)
	t.Logf("webhook set: url=%s", webhookURL)

	// Wait for agent greeting (auto-sent on creation).
	agentGreeting := ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
		e := sn.GetMessageEnvelope()
		return e != nil && e.SenderId == agentUserID
	})
	convID := agentGreeting.GetMessageEnvelope().ConversationId
	t.Logf("agent conversation established: conv_id=%d", convID)

	return &agentTestEnv{
		userID:      userID,
		userToken:   userToken,
		agentUserID: agentUserID,
		token:       agentToken,
		secretKey:   agentSecretKey,
		convID:      convID,
		ws:          ws,
		webhook:     webhookSrv,
	}
}

func strPtr(s string) *string { return &s }

// waitForEventType waits for a webhook update matching the specified content type.
// It uses a predicate-based approach since WebhookEventType is deleted.
func (s *testWebhookServer) waitForEventType(t *testing.T, timeout time.Duration, match func(*apiv1.Update) bool) *apiv1.Update {
	t.Helper()
	return s.waitForUpdate(t, timeout, match)
}

// Update predicate helpers for common event types.
// Initial contact and system messages can arrive after a subscription starts.
// Correlate each delivery to the actual send and its expected revision.
func agentMessage(convID, messageID int64, kind sharedv1.MessageType, edited bool) func(*apiv1.Update) bool {
	return func(u *apiv1.Update) bool {
		msg := u.GetSnUpdate().GetMessageEnvelope()
		return msg != nil && msg.GetConversationId() == convID && msg.GetMessageId() == messageID &&
			msg.GetBody().GetType() == kind && msg.GetEdited() == edited
	}
}

func isContactAddedUpdate(u *apiv1.Update) bool {
	return u.GetSnUpdate().GetContactAdded() != nil
}

// Wait for the actual invitation on the channel under test. Other system
// messages can still be in flight when the invitation RPC returns.
func agentJoined(groupID, agentID int32) func(*apiv1.Update) bool {
	return func(u *apiv1.Update) bool {
		envelope := u.GetSnUpdate().GetMessageEnvelope()
		group := envelope.GetBody().GetGroup()
		if envelope.GetConversationId() != int64(groupID) || group.GetGroupId() != groupID {
			return false
		}
		for _, member := range group.GetMemberJoined().GetMembers() {
			if member.GetUserId() == agentID {
				return true
			}
		}
		return false
	}
}

func isRemovedFromGroupUpdate(u *apiv1.Update) bool {
	return u.GetSnUpdate().GetRemovedFromGroup() != nil
}

func isGroupDissolvedUpdate(u *apiv1.Update) bool {
	return u.GetSnUpdate().GetGroupDissolved() != nil
}

func isCardActionUpdate(u *apiv1.Update) bool {
	return u.GetNonSnUpdate().GetCardAction() != nil
}
