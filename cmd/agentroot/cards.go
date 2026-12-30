package main

import (
	"fmt"

	ac "github.com/kerynex/kerynex-x/adaptivecard"
)

// agentCreatedCard builds a self-contained Adaptive Card for a newly created
// agent. It includes credentials, a security warning, and next-step guidance
// so that no supplementary text message is needed after the card is sent.
func agentCreatedCard(name, username string, agentID int32, token, secretKey string) *ac.Card {
	return ac.NewCard().
		SetFallbackText(fmt.Sprintf(
			"Agent Created\nName: %s\nUsername: %s\nAgent ID: %d\nToken: %s\nSecret Key: %s",
			name, username, agentID, token, secretKey,
		)).
		AddBody(ac.NewTextBlock(fmt.Sprintf("AI Agent Created: %s (@%s)", name, username)).
			SetSize(ac.SizeLarge).
			SetWeight(ac.WeightBolder)).
		AddBody(ac.NewFactSet(
			ac.Fact{Title: "Name", Value: name},
			ac.Fact{Title: "Username", Value: "@" + username},
			ac.Fact{Title: "Agent ID", Value: fmt.Sprintf("%d", agentID)},
			ac.Fact{Title: "Token", Value: token},
			ac.Fact{Title: "Secret Key", Value: secretKey},
		)).
		AddBody(ac.NewTextBlock("Save the token and secret key securely. They will not be shown again.").
			SetColor(ac.ColorAttention).
			SetWrap(true)).
		AddBody(ac.NewTextBlock("You can now configure Webhook, Commands, or Mini App for this agent. Tell me what you'd like to set up!").
			SetWrap(true))
}

// createAgentFormCard builds an Adaptive Card with a form for creating a new agent.
func createAgentFormCard() *ac.Card {
	return ac.NewCard().
		AddBody(ac.NewTextBlock("Create New Agent").
			SetSize(ac.SizeLarge).
			SetWeight(ac.WeightBolder)).
		AddBody(ac.NewInputText("username").
			SetLabel("Username").
			SetPlaceholder("alphanumeric and underscores").
			SetRequired(true)).
		AddBody(ac.NewInputText("display_name").
			SetLabel("Display Name").
			SetPlaceholder("Human-readable name").
			SetRequired(true)).
		AddAction(ac.NewActionSubmit("Create", map[string]any{"verb": "create_agent"}).
			SetStyle(ac.ActionPositive))
}

// formErrorCard builds a card that shows an error message at the top of a form.
// It wraps the error in a Container with StyleAttention (red) so the user can
// see what went wrong and correct their input.
func formErrorCard(errMsg string) *ac.Card {
	return ac.NewCard().
		AddBody(ac.NewContainer(
			ac.NewTextBlock(errMsg).
				SetColor(ac.ColorAttention).
				SetWrap(true),
		).SetStyle(ac.StyleAttention))
}

// createAgentFormSuccessCard replaces the create-agent form after successful creation.
// Shows a green confirmation with the new agent's details.
func createAgentFormSuccessCard(username, displayName string) *ac.Card {
	return ac.NewCard().
		AddBody(ac.NewContainer(
			ac.NewTextBlock("Agent Created").
				SetSize(ac.SizeLarge).
				SetWeight(ac.WeightBolder),
			ac.NewFactSet(
				ac.Fact{Title: "Username", Value: "@" + username},
				ac.Fact{Title: "Display Name", Value: displayName},
			),
			ac.NewTextBlock("Credentials have been sent in a separate message below.").
				SetSubtle(true).
				SetWrap(true),
		).SetStyle(ac.StyleGood))
}

// webhookFormSuccessCard replaces the webhook form after successful configuration.
// Shows a green confirmation with the configured details.
func webhookFormSuccessCard(username, url string) *ac.Card {
	return ac.NewCard().
		AddBody(ac.NewContainer(
			ac.NewTextBlock("Webhook Configured").
				SetSize(ac.SizeLarge).
				SetWeight(ac.WeightBolder),
			ac.NewFactSet(
				ac.Fact{Title: "Agent", Value: "@" + username},
				ac.Fact{Title: "URL", Value: url},
			),
		).SetStyle(ac.StyleGood))
}

// setWebhookFormCard builds an Adaptive Card with a form for setting a webhook URL.
// The username field is pre-populated with the user's agents.
func setWebhookFormCard(usernames []string) *ac.Card {
	choices := ac.NewInputChoiceSet("username").
		SetLabel("Agent").
		SetRequired(true).
		SetPlaceholder("Select an agent")

	for _, u := range usernames {
		choices.AddChoice("@"+u, u)
	}

	return ac.NewCard().
		AddBody(ac.NewTextBlock("Set Webhook").
			SetSize(ac.SizeLarge).
			SetWeight(ac.WeightBolder)).
		AddBody(choices).
		AddBody(ac.NewInputText("url").
			SetLabel("Webhook URL").
			SetPlaceholder("https://example.com/webhook").
			SetRequired(true)).
		AddAction(ac.NewActionSubmit("Set Webhook", map[string]any{"verb": "set_webhook"}).
			SetStyle(ac.ActionPositive))
}
