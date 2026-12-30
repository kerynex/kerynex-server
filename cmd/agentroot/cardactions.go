package main

import (
	"context"
	"encoding/json"
	"fmt"

	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-x/agentic"
	"github.com/kerynex/kerynex-x/kxlog"
	"go.uber.org/zap"
)

// cardActionCreateAgent handles the "create_agent" card action verb.
// It creates a new agent from form data, replaces the form card with a
// success state, sends a credential card, and answers the card action
// with a toast notification.
func cardActionCreateAgent(platform *PlatformClient) agentic.Handler {
	return func(ctx context.Context, u *agentic.IncomingUpdate) error {
		ca := u.CardAction
		if ca == nil {
			return nil
		}
		data := cardActionData(ca)

		answer := func(text string, alert bool) error {
			return u.Channel.AnswerCardAction(ctx, u.ConversationID, u.MessageID, ca.GetActionId(), text, alert)
		}

		username, _ := data["username"].(string)
		displayName, _ := data["display_name"].(string)
		if username == "" || displayName == "" {
			return answer("Please fill in both username and display name.", true)
		}

		resp, err := platform.CreateAgent(ctx, u.UserID, username, displayName, "")
		if err != nil {
			kxlog.Warn("card action create_agent failed",
				zap.Int32("user_id", u.UserID),
				zap.Error(err),
			)
			// Edit the original card to show the error.
			if editErr := agentic.EditAdaptiveCard(ctx, u.Channel, u.ConversationID, u.MessageID,
				formErrorCard(userFriendlyError(err))); editErr != nil {
				kxlog.Warn("failed to edit card with error state", zap.Error(editErr))
			}
			return answer(userFriendlyError(err), true)
		}

		// Replace the form card with a success state.
		profile := resp.GetProfile().GetUser()
		if editErr := agentic.EditAdaptiveCard(ctx, u.Channel, u.ConversationID, u.MessageID,
			createAgentFormSuccessCard(username, profile.GetNickname())); editErr != nil {
			kxlog.Warn("failed to edit card with success state", zap.Error(editErr))
		}

		// Send credentials in a separate card.
		card := agentCreatedCard(
			profile.GetNickname(),
			profile.GetUsername(),
			profile.GetUserId(),
			resp.GetToken(),
			resp.GetSecretKey(),
		)
		if err := agentic.SendAdaptiveCard(ctx, u.Channel, u.ConversationID, card); err != nil {
			kxlog.Warn("failed to send agent created card", zap.Error(err))
		}
		return answer(fmt.Sprintf("Agent @%s created successfully.", username), false)
	}
}

// cardActionSetWebhook handles the "set_webhook" card action verb.
// It configures the webhook, replaces the form card with a success state,
// and answers the card action with a toast notification.
func cardActionSetWebhook(platform *PlatformClient) agentic.Handler {
	return func(ctx context.Context, u *agentic.IncomingUpdate) error {
		ca := u.CardAction
		if ca == nil {
			return nil
		}
		data := cardActionData(ca)

		answer := func(text string, alert bool) error {
			return u.Channel.AnswerCardAction(ctx, u.ConversationID, u.MessageID, ca.GetActionId(), text, alert)
		}

		username, _ := data["username"].(string)
		url, _ := data["url"].(string)
		if username == "" || url == "" {
			return answer("Please select an agent and enter a webhook URL.", true)
		}

		if err := platform.SetDeliveryConfig(ctx, u.UserID, username, sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBHOOK, url); err != nil {
			kxlog.Warn("card action set_webhook failed",
				zap.Int32("user_id", u.UserID),
				zap.Error(err),
			)
			// Edit the original card to show the error.
			if editErr := agentic.EditAdaptiveCard(ctx, u.Channel, u.ConversationID, u.MessageID,
				formErrorCard(userFriendlyError(err))); editErr != nil {
				kxlog.Warn("failed to edit card with error state", zap.Error(editErr))
			}
			return answer(userFriendlyError(err), true)
		}

		// Replace the form card with a success state.
		if editErr := agentic.EditAdaptiveCard(ctx, u.Channel, u.ConversationID, u.MessageID,
			webhookFormSuccessCard(username, url)); editErr != nil {
			kxlog.Warn("failed to edit card with success state", zap.Error(editErr))
		}
		return answer(fmt.Sprintf("Webhook configured for @%s.", username), false)
	}
}

// cardActionData parses the card action's JSON data into a map.
func cardActionData(ca *sharedv1.CardActionPayload) map[string]any {
	if ca == nil || ca.GetActionData() == "" {
		return nil
	}
	var data map[string]any
	_ = json.Unmarshal([]byte(ca.GetActionData()), &data)
	return data
}
