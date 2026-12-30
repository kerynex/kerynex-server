//go:build e2e

package e2etest

import (
	"context"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testCardJSON = `{
  "type": "AdaptiveCard",
  "version": "1.5",
  "$schema": "http://adaptivecards.io/schemas/adaptive-card.json",
  "body": [
    {"type": "TextBlock", "text": "Pick a color", "size": "Large", "weight": "Bolder"},
    {"type": "TextBlock", "text": "Which color do you prefer?"},
    {
      "type": "Input.ChoiceSet",
      "id": "color",
      "style": "expanded",
      "choices": [
        {"title": "Red", "value": "red"},
        {"title": "Blue", "value": "blue"}
      ]
    }
  ],
  "actions": [
    {"type": "Action.Submit", "title": "Vote", "data": {"verb": "vote"}},
    {"type": "Action.OpenUrl", "title": "Visit Docs", "url": "https://example.com/docs"}
  ]
}`

const testEditedCardJSON = `{
  "type": "AdaptiveCard",
  "version": "1.5",
  "$schema": "http://adaptivecards.io/schemas/adaptive-card.json",
  "body": [
    {"type": "TextBlock", "text": "Color Selected", "size": "Large", "weight": "Bolder"},
    {"type": "TextBlock", "text": "You selected: Blue"}
  ]
}`

// TestAgent_CardLifecycle exercises the complete Adaptive Card interaction:
//
//  1. Agent sends an Adaptive Card message
//  2. User receives the card via WS push (verify structure)
//  3. User submits a card action (SubmitCardAction)
//  4. Agent receives CARD_ACTION webhook (verify data)
//  5. Agent answers the card action (AnswerCardAction with toast text)
//  6. Agent edits the card to reflect the selection (EditMessage)
//  7. User receives the edited card via WS push (verify updated_at, new content)
//  8. Verify edited card persisted via GetMessage
//  9. Agent recalls the card (RecallMessage)
//  10. User receives recall notification via WS push
func TestAgent_CardLifecycle(t *testing.T) {
	ctx := context.Background()
	agent := setupTestAgent(t)
	agentClient := env.Message

	// Drain setup updates.
	time.Sleep(500 * time.Millisecond)
	agent.ws.DrainUpdates()

	// ── Step 1: Agent sends an Adaptive Card message ──
	cardResp, err := agentClient.SendMessage(ctx, withAgentAuth(agent.token, &apiv1.SendMessageRequest{
		ConversationId:  agent.convID,
		ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{
			Type: sharedv1.MessageType_MESSAGE_TYPE_CARD,
			Content: &sharedv1.MessageBody_Card{Card: &sharedv1.CardContent{
				CardJson:     testCardJSON,
				FallbackText: "Pick a color: Red or Blue",
			}},
		},
	}))
	require.NoError(t, err)
	cardMsgID := cardResp.Msg.MessageId
	t.Logf("agent sent card, msg_id=%d", cardMsgID)

	// ── Step 2: User receives the card via WS push ──
	cardUpdate := agent.ws.WaitForSnUpdate(15*time.Second, func(sn *sharedv1.SnUpdate) bool {
		e := sn.GetMessageEnvelope()
		return e != nil && e.MessageId == cardMsgID
	})
	card := cardUpdate.GetMessageEnvelope()
	require.NotNil(t, card)
	cc := card.Body.GetCard()
	require.NotNil(t, cc, "expected CardContent in body")
	assert.Contains(t, cc.CardJson, "Pick a color")
	assert.Equal(t, "Pick a color: Red or Blue", cc.FallbackText)
	t.Logf("received card: fallback=%q json_len=%d", cc.FallbackText, len(cc.CardJson))

	// ── Step 3: User submits a card action (Action.Submit) ──
	actionResp, err := env.Message.SubmitCardAction(ctx, WithAuth(agent.userToken, &apiv1.SubmitCardActionRequest{
		ConversationId: agent.convID,
		MessageId:      cardMsgID,
		ActionData:     `{"verb":"vote","color":"blue"}`,
		Verb:           "vote",
	}))
	require.NoError(t, err)
	require.NotEmpty(t, actionResp.Msg.ActionId)
	t.Logf("user submitted card action, action_id=%s", actionResp.Msg.ActionId)

	// ── Step 4: Agent receives CARD_ACTION webhook ──
	actionEvent := agent.webhook.waitForEventType(t, 15*time.Second, isCardActionUpdate)
	ca := actionEvent.GetNonSnUpdate().GetCardAction()
	require.NotNil(t, ca)
	assert.Contains(t, ca.ActionData, "blue")
	assert.Equal(t, "vote", ca.Verb)
	assert.Equal(t, agent.userID, ca.SenderId)
	assert.Equal(t, agent.convID, ca.ConversationId)
	assert.Equal(t, cardMsgID, ca.MessageId)
	t.Logf("webhook received card action: id=%s verb=%s sender=%d", ca.ActionId, ca.Verb, ca.SenderId)

	// ── Step 5: Agent answers the card action ──
	_, err = agentClient.AnswerCardAction(ctx, withAgentAuth(agent.token, &apiv1.AnswerCardActionRequest{
		ConversationId: ca.ConversationId,
		MessageId:      ca.MessageId,
		ActionId:       ca.ActionId,
		Text:           strPtr("You chose Blue!"),
		ShowAlert:      false,
	}))
	require.NoError(t, err)
	t.Log("agent answered card action")

	// ── Step 6: Agent edits the card ──
	_, err = agentClient.EditMessage(ctx, withAgentAuth(agent.token, &apiv1.EditMessageRequest{
		ConversationId: agent.convID,
		MessageId:      cardMsgID,
		NewBody: &sharedv1.MessageBody{
			Type: sharedv1.MessageType_MESSAGE_TYPE_CARD,
			Content: &sharedv1.MessageBody_Card{Card: &sharedv1.CardContent{
				CardJson:     testEditedCardJSON,
				FallbackText: "Color Selected: Blue",
			}},
		},
	}))
	require.NoError(t, err)
	t.Log("agent edited card")

	// ── Step 7: User receives edited card via WS push ──
	editedUpdate := agent.ws.WaitForSnUpdate(15*time.Second, func(sn *sharedv1.SnUpdate) bool {
		e := sn.GetMessageEnvelope()
		if e == nil || e.MessageId != cardMsgID {
			return false
		}
		c := e.Body.GetCard()
		return c != nil && c.FallbackText == "Color Selected: Blue"
	})
	editedEnv := editedUpdate.GetMessageEnvelope()
	require.NotNil(t, editedEnv)
	assert.Positive(t, editedEnv.GetUpdatedAt(), "updated_at should be set")
	editedCard := editedEnv.Body.GetCard()
	require.NotNil(t, editedCard)
	assert.Contains(t, editedCard.CardJson, "Color Selected")
	assert.Equal(t, "Color Selected: Blue", editedCard.FallbackText)
	t.Logf("received edited card: fallback=%q updated_at=%d", editedCard.FallbackText, editedEnv.GetUpdatedAt())

	// ── Step 8: Verify edited card persisted via GetMessage ──
	getMsgResp, err := env.Message.GetMessage(ctx, WithAuth(agent.userToken, &apiv1.GetMessageRequest{
		ConversationId: agent.convID,
		MessageId:      cardMsgID,
	}))
	require.NoError(t, err)
	persistedCard := getMsgResp.Msg.Message.Body.GetCard()
	require.NotNil(t, persistedCard)
	assert.Contains(t, persistedCard.CardJson, "Color Selected")
	assert.Equal(t, "Color Selected: Blue", persistedCard.FallbackText)
	assert.Positive(t, getMsgResp.Msg.Message.GetUpdatedAt())
	t.Log("GetMessage verified edited card")

	// ── Step 9: Agent recalls the card ──
	_, err = agentClient.RecallMessage(ctx, withAgentAuth(agent.token, &apiv1.RecallMessageRequest{
		ConversationId: agent.convID,
		MessageId:      cardMsgID,
	}))
	require.NoError(t, err)
	t.Log("agent recalled card")

	// ── Step 10: User receives recall notification ──
	recallUpdate := agent.ws.WaitForSnUpdate(15*time.Second, func(sn *sharedv1.SnUpdate) bool {
		e := sn.GetMessageEnvelope()
		if e == nil || e.MessageId != cardMsgID {
			return false
		}
		return e.Body != nil && e.Body.GetRecalled() != nil
	})
	recalledEnv := recallUpdate.GetMessageEnvelope()
	require.NotNil(t, recalledEnv)
	assert.Equal(t, sharedv1.MessageType_MESSAGE_TYPE_RECALLED, recalledEnv.Body.Type)
	t.Log("received recall notification")

	// Verify recalled via GetMessage.
	getRecalled, err := env.Message.GetMessage(ctx, WithAuth(agent.userToken, &apiv1.GetMessageRequest{
		ConversationId: agent.convID,
		MessageId:      cardMsgID,
	}))
	require.NoError(t, err)
	assert.Equal(t, sharedv1.MessageType_MESSAGE_TYPE_RECALLED, getRecalled.Msg.Message.Body.Type)
	t.Log("GetMessage verified recall")
}

// TestAgent_CardMultipleActions verifies that multiple users can submit
// different actions on the same card and the agent receives each one.
func TestAgent_CardMultipleActions(t *testing.T) {
	ctx := context.Background()
	agent := setupTestAgent(t)
	agentClient := env.Message

	time.Sleep(500 * time.Millisecond)
	agent.ws.DrainUpdates()

	// Agent sends a card.
	cardResp, err := agentClient.SendMessage(ctx, withAgentAuth(agent.token, &apiv1.SendMessageRequest{
		ConversationId:  agent.convID,
		ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{
			Type: sharedv1.MessageType_MESSAGE_TYPE_CARD,
			Content: &sharedv1.MessageBody_Card{Card: &sharedv1.CardContent{
				CardJson:     testCardJSON,
				FallbackText: "Vote: A, B, or C",
			}},
		},
	}))
	require.NoError(t, err)
	cardMsgID := cardResp.Msg.MessageId

	// Wait for card to arrive.
	agent.ws.WaitForSnUpdate(15*time.Second, func(sn *sharedv1.SnUpdate) bool {
		e := sn.GetMessageEnvelope()
		return e != nil && e.MessageId == cardMsgID
	})

	// User submits action A, then B in sequence.
	for _, verb := range []string{"vote_a", "vote_b"} {
		actionData := fmt.Sprintf(`{"verb":"%s"}`, verb)
		_, err := env.Message.SubmitCardAction(ctx, WithAuth(agent.userToken, &apiv1.SubmitCardActionRequest{
			ConversationId: agent.convID,
			MessageId:      cardMsgID,
			ActionData:     actionData,
			Verb:           verb,
		}))
		require.NoError(t, err)

		evt := agent.webhook.waitForEventType(t, 15*time.Second, isCardActionUpdate)
		assert.Equal(t, verb, evt.GetNonSnUpdate().GetCardAction().Verb)

		_, err = agentClient.AnswerCardAction(ctx, withAgentAuth(agent.token, &apiv1.AnswerCardActionRequest{
			ConversationId: evt.GetNonSnUpdate().GetCardAction().ConversationId,
			MessageId:      evt.GetNonSnUpdate().GetCardAction().MessageId,
			ActionId:       evt.GetNonSnUpdate().GetCardAction().ActionId,
			Text:           strPtr(fmt.Sprintf("Voted: %s", verb)),
		}))
		require.NoError(t, err)
		t.Logf("card action %s: received and answered", verb)
	}
}
