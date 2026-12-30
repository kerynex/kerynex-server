package main

import (
	"context"
	"fmt"
	"strings"

	"charm.land/fantasy"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-x/agentic"
	"github.com/kerynex/kerynex-x/kxutil"
)

// newAgentTools creates the full set of LLM tools for agent management.
func newAgentTools(platform *PlatformClient) []fantasy.AgentTool {
	return []fantasy.AgentTool{
		createAgentTool(platform),
		listMyAgentsTool(platform),
		getAgentTool(platform),
		deleteAgentTool(platform),
		regenerateTokenTool(platform),
		setWebhookTool(platform),
		deleteWebhookTool(platform),
		enableWebsocketTool(platform),
		setCommandsTool(platform),
		addCommandTool(platform),
		removeCommandTool(platform),
		setMiniAppTool(platform),
		removeMiniAppTool(platform),
		setVisibilityTool(platform),
		sendCardTool(platform),
		showHelpTool(),
	}
}

// Only a status may enter tool output, subsequent model calls or memory.
func deliveryStatus(err error) fantasy.ToolResponse {
	resp := fantasy.NewTextResponse("Delivered directly to the user.")
	if err != nil {
		resp = fantasy.NewTextErrorResponse("Private delivery failed. Check the agent state and use /token if a new token is needed.")
	}
	resp.StopTurn = true
	return resp
}

func privateReply(ctx context.Context, text string) fantasy.ToolResponse {
	ch := agentic.ChannelFromContext(ctx)
	convID := agentic.ConversationIDFromContext(ctx)
	if ch == nil || !kxutil.IsPrivateConversation(convID) {
		return fantasy.NewTextErrorResponse("Private delivery is required.")
	}
	return deliveryStatus(agentic.SendText(ctx, ch, convID, text))
}

func createAgentTool(platform *PlatformClient) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		"create_agent",
		"Create a new AI agent with a username and display name.",
		func(ctx context.Context, input struct {
			Username    string `json:"username" jsonschema:"description=Agent username (alphanumeric and underscores). Must be unique."`
			DisplayName string `json:"display_name" jsonschema:"description=Human-readable display name for the agent"`
		}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			userID := agentic.UserIDFromContext(ctx)
			ch := agentic.ChannelFromContext(ctx)
			convID := agentic.ConversationIDFromContext(ctx)
			if ch == nil || !kxutil.IsPrivateConversation(convID) || userID <= 0 {
				return fantasy.NewTextErrorResponse("Private delivery is required."), nil
			}
			resp, err := platform.CreateAgent(ctx, userID, input.Username, input.DisplayName, "")
			if err != nil {
				return fantasy.NewTextErrorResponse(userFriendlyError(err)), nil
			}
			u := resp.GetProfile().GetUser()
			card := agentCreatedCard(u.GetNickname(), u.GetUsername(), u.GetUserId(), resp.GetToken(), resp.GetSecretKey())
			return deliveryStatus(agentic.SendAdaptiveCard(ctx, ch, convID, card)), nil
		},
	)
}

func listMyAgentsTool(platform *PlatformClient) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		"list_my_agents",
		"List all AI agents owned by the current user.",
		func(ctx context.Context, _ struct{}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			userID := agentic.UserIDFromContext(ctx)
			agents, err := platform.ListMyAgents(ctx, userID)
			if err != nil {
				return fantasy.NewTextErrorResponse(userFriendlyError(err)), nil
			}
			if len(agents) == 0 {
				return fantasy.NewTextResponse("You have no agents. I can create one for you — just tell me the username and display name."), nil
			}

			var b strings.Builder
			b.WriteString("**Your Agents**\n\n")
			for _, a := range agents {
				u := a.GetUser()
				status := "active"
				if a.GetStatus() == sharedv1.AgentStatus_AGENT_STATUS_DELETED {
					status = "deleted"
				}
				mode := "webhook"
				if a.GetDeliveryMode() == sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBSOCKET {
					mode = "websocket"
				}
				vis := "private"
				if a.GetVisibility() == sharedv1.AgentVisibility_AGENT_VISIBILITY_PUBLIC {
					vis = "public"
				}
				fmt.Fprintf(&b, "- **%s** (@%s) — ID: %d, status: %s, mode: %s, visibility: %s\n", u.GetNickname(), u.GetUsername(), u.GetUserId(), status, mode, vis)
			}
			return privateReply(ctx, b.String()), nil
		},
	)
}

func getAgentTool(platform *PlatformClient) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		"get_agent",
		"View details of a specific AI agent by username.",
		func(ctx context.Context, input struct {
			Username string `json:"username" jsonschema:"description=Agent username"`
		}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			userID := agentic.UserIDFromContext(ctx)
			resp, err := platform.GetAgent(ctx, userID, input.Username)
			if err != nil {
				return fantasy.NewTextErrorResponse(userFriendlyError(err)), nil
			}
			p := resp.GetProfile()
			u := p.GetUser()

			mode := "webhook"
			if p.GetDeliveryMode() == sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBSOCKET {
				mode = "websocket"
			}

			var b strings.Builder
			fmt.Fprintf(&b, "**%s** (@%s)\n\n", u.GetNickname(), u.GetUsername())
			fmt.Fprintf(&b, "- **Status:** %s\n\n", p.GetStatus().String())
			fmt.Fprintf(&b, "- **Delivery:** %s\n\n", mode)
			fmt.Fprintf(&b, "- **Visibility:** %s\n\n", p.GetVisibility().String())
			fmt.Fprintf(&b, "- **Token prefix:** %s\n\n", p.GetTokenPrefix())
			fmt.Fprintf(&b, "- **Secret key prefix:** %s\n\n", p.GetSecretKeyPrefix())
			fmt.Fprintf(&b, "- **Mini App enabled:** %v\n\n", p.GetMiniAppEnabled())
			if p.GetMiniAppUrl() != "" {
				fmt.Fprintf(&b, "- **Mini App URL:** %s\n\n", p.GetMiniAppUrl())
			}
			if len(p.GetCommands()) > 0 {
				b.WriteString("- **Commands:**\n\n")
				for _, cmd := range p.GetCommands() {
					fmt.Fprintf(&b, "  - `/%s` — %s\n\n", cmd.GetCommand(), cmd.GetDescription())
				}
			}
			return privateReply(ctx, b.String()), nil
		},
	)
}

func deleteAgentTool(platform *PlatformClient) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		"delete_agent",
		"Delete an AI agent by username.",
		func(ctx context.Context, input struct {
			Username string `json:"username" jsonschema:"description=Agent username"`
		}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			userID := agentic.UserIDFromContext(ctx)
			if err := platform.DeleteAgent(ctx, userID, input.Username); err != nil {
				return fantasy.NewTextErrorResponse(userFriendlyError(err)), nil
			}
			return fantasy.NewTextResponse(fmt.Sprintf("Agent @%s has been deleted.", input.Username)), nil
		},
	)
}

func regenerateTokenTool(platform *PlatformClient) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		"regenerate_token",
		"Regenerate the API token for an agent. The old token becomes invalid immediately.",
		func(ctx context.Context, input struct {
			Username string `json:"username" jsonschema:"description=Agent username"`
		}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			userID := agentic.UserIDFromContext(ctx)
			ch := agentic.ChannelFromContext(ctx)
			convID := agentic.ConversationIDFromContext(ctx)
			if ch == nil || !kxutil.IsPrivateConversation(convID) || userID <= 0 {
				return fantasy.NewTextErrorResponse("Private delivery is required."), nil
			}
			token, err := platform.RegenerateToken(ctx, userID, input.Username)
			if err != nil {
				return fantasy.NewTextErrorResponse(userFriendlyError(err)), nil
			}
			return privateReply(ctx, fmt.Sprintf("Token regenerated for @%s\n\n**New Token:** `%s`\n\nThe old token is now invalid.", input.Username, token)), nil
		},
	)
}

func setWebhookTool(platform *PlatformClient) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		"set_webhook",
		"Set the webhook URL for an agent. The server will deliver events to this URL via HTTP POST.",
		func(ctx context.Context, input struct {
			Username string `json:"username" jsonschema:"description=Agent username"`
			URL      string `json:"url" jsonschema:"description=Webhook URL that will receive event deliveries"`
		}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			userID := agentic.UserIDFromContext(ctx)
			if err := platform.SetDeliveryConfig(ctx, userID, input.Username, sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBHOOK, input.URL); err != nil {
				return fantasy.NewTextErrorResponse(userFriendlyError(err)), nil
			}
			return privateReply(ctx, fmt.Sprintf("Webhook configured for @%s\n\n**URL:** %s\n\nUse the agent's secret key to verify webhook signatures (X-Kerynex-Signature header).", input.Username, input.URL)), nil
		},
	)
}

func deleteWebhookTool(platform *PlatformClient) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		"delete_webhook",
		"Remove the webhook delivery for an agent. Events will stop being delivered.",
		func(ctx context.Context, input struct {
			Username string `json:"username" jsonschema:"description=Agent username"`
		}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			userID := agentic.UserIDFromContext(ctx)
			if err := platform.SetDeliveryConfig(ctx, userID, input.Username, sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_UNSPECIFIED, ""); err != nil {
				return fantasy.NewTextErrorResponse(userFriendlyError(err)), nil
			}
			return fantasy.NewTextResponse(fmt.Sprintf("Delivery stopped for @%s. Configure a webhook or enable WebSocket to resume.", input.Username)), nil
		},
	)
}

func enableWebsocketTool(platform *PlatformClient) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		"enable_websocket",
		"Enable WebSocket delivery mode for an agent. Events will be streamed in real-time.",
		func(ctx context.Context, input struct {
			Username string `json:"username" jsonschema:"description=Agent username"`
		}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			userID := agentic.UserIDFromContext(ctx)
			if err := platform.SetDeliveryConfig(ctx, userID, input.Username, sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBSOCKET, ""); err != nil {
				return fantasy.NewTextErrorResponse(userFriendlyError(err)), nil
			}
			return fantasy.NewTextResponse(fmt.Sprintf("WebSocket mode enabled for @%s. Connect to /ws to receive events.", input.Username)), nil
		},
	)
}

func setCommandsTool(platform *PlatformClient) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		"set_commands",
		"Register slash commands for an agent. Each command is in 'name:description' format. Use underscores for spaces in descriptions. Omit commands to clear all.",
		func(ctx context.Context, input struct {
			Username string   `json:"username" jsonschema:"description=Agent username"`
			Commands []string `json:"commands" jsonschema:"description=Commands in name:description format. Use underscores for spaces in descriptions."`
		}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			userID := agentic.UserIDFromContext(ctx)

			var commands []*sharedv1.AgentCommandInfo
			for _, arg := range input.Commands {
				parts := strings.SplitN(arg, ":", 2)
				if len(parts) != 2 {
					return fantasy.NewTextErrorResponse(fmt.Sprintf("Invalid format %q. Use name:description.", arg)), nil
				}
				commands = append(commands, &sharedv1.AgentCommandInfo{
					Command:     parts[0],
					Description: strings.ReplaceAll(parts[1], "_", " "),
				})
			}

			if err := platform.SetCommands(ctx, userID, input.Username, commands); err != nil {
				return fantasy.NewTextErrorResponse(userFriendlyError(err)), nil
			}
			if len(commands) == 0 {
				return fantasy.NewTextResponse(fmt.Sprintf("All commands cleared for @%s.", input.Username)), nil
			}
			return fantasy.NewTextResponse(fmt.Sprintf("%d commands registered for @%s.", len(commands), input.Username)), nil
		},
	)
}

func addCommandTool(platform *PlatformClient) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		"add_command",
		"Add a single slash command to an agent. If a command with the same name exists, it is updated.",
		func(ctx context.Context, input struct {
			Username    string `json:"username" jsonschema:"description=Agent username"`
			Command     string `json:"command" jsonschema:"description=Command name (without the / prefix)"`
			Description string `json:"description" jsonschema:"description=Command description shown to users"`
		}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			userID := agentic.UserIDFromContext(ctx)
			if err := platform.AddCommand(ctx, userID, input.Username, input.Command, input.Description); err != nil {
				return fantasy.NewTextErrorResponse(userFriendlyError(err)), nil
			}
			return fantasy.NewTextResponse(fmt.Sprintf("Command /%s added for @%s.", input.Command, input.Username)), nil
		},
	)
}

func removeCommandTool(platform *PlatformClient) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		"remove_command",
		"Remove a single slash command from an agent by name.",
		func(ctx context.Context, input struct {
			Username string `json:"username" jsonschema:"description=Agent username"`
			Command  string `json:"command" jsonschema:"description=Command name to remove (without the / prefix)"`
		}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			userID := agentic.UserIDFromContext(ctx)
			if err := platform.RemoveCommand(ctx, userID, input.Username, input.Command); err != nil {
				return fantasy.NewTextErrorResponse(userFriendlyError(err)), nil
			}
			return fantasy.NewTextResponse(fmt.Sprintf("Command /%s removed from @%s.", input.Command, input.Username)), nil
		},
	)
}

func setMiniAppTool(platform *PlatformClient) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		"set_miniapp",
		"Configure a Mini App URL for an agent. The Mini App will be accessible from the agent's chat.",
		func(ctx context.Context, input struct {
			Username string `json:"username" jsonschema:"description=Agent username"`
			URL      string `json:"url" jsonschema:"description=Mini App URL"`
		}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			userID := agentic.UserIDFromContext(ctx)
			if err := platform.SetMiniApp(ctx, userID, input.Username, true, input.URL, nil, 0); err != nil {
				return fantasy.NewTextErrorResponse(userFriendlyError(err)), nil
			}
			return privateReply(ctx, fmt.Sprintf("Mini App configured for @%s\n\n**URL:** %s", input.Username, input.URL)), nil
		},
	)
}

func removeMiniAppTool(platform *PlatformClient) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		"remove_miniapp",
		"Remove the Mini App from an agent.",
		func(ctx context.Context, input struct {
			Username string `json:"username" jsonschema:"description=Agent username"`
		}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			userID := agentic.UserIDFromContext(ctx)
			if err := platform.SetMiniApp(ctx, userID, input.Username, false, "", nil, 0); err != nil {
				return fantasy.NewTextErrorResponse(userFriendlyError(err)), nil
			}
			return fantasy.NewTextResponse(fmt.Sprintf("Mini App removed for @%s.", input.Username)), nil
		},
	)
}

func setVisibilityTool(platform *PlatformClient) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		"set_visibility",
		"Set an agent's visibility to public or private. Public agents are discoverable by all users.",
		func(ctx context.Context, input struct {
			Username   string `json:"username" jsonschema:"description=Agent username"`
			Visibility string `json:"visibility" jsonschema:"description=Visibility level: public or private,enum=public,enum=private"`
		}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			var vis sharedv1.AgentVisibility
			switch strings.ToLower(input.Visibility) {
			case "public":
				vis = sharedv1.AgentVisibility_AGENT_VISIBILITY_PUBLIC
			case "private":
				vis = sharedv1.AgentVisibility_AGENT_VISIBILITY_PRIVATE
			default:
				return fantasy.NewTextErrorResponse("Invalid visibility. Use 'public' or 'private'."), nil
			}
			userID := agentic.UserIDFromContext(ctx)
			if err := platform.SetVisibility(ctx, userID, input.Username, vis); err != nil {
				return fantasy.NewTextErrorResponse(userFriendlyError(err)), nil
			}
			return fantasy.NewTextResponse(fmt.Sprintf("Visibility for @%s set to **%s**.", input.Username, strings.ToLower(input.Visibility))), nil
		},
	)
}

func sendCardTool(platform *PlatformClient) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		"send_card",
		"Send an interactive Adaptive Card form to the user. Available card types: 'create_agent_form' (form to create a new agent), 'set_webhook_form' (form to set a webhook URL for an existing agent).",
		func(ctx context.Context, input struct {
			CardType string `json:"card_type" jsonschema:"description=Card type to send: create_agent_form or set_webhook_form"`
		}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			ch := agentic.ChannelFromContext(ctx)
			convID := agentic.ConversationIDFromContext(ctx)
			if ch == nil || convID == 0 {
				return fantasy.NewTextErrorResponse("No active channel available."), nil
			}

			var card any
			switch input.CardType {
			case "create_agent_form":
				card = createAgentFormCard()
			case "set_webhook_form":
				userID := agentic.UserIDFromContext(ctx)
				agents, err := platform.ListMyAgents(ctx, userID)
				if err != nil {
					return fantasy.NewTextErrorResponse("Failed to list agents: " + err.Error()), nil //nolint:nilerr
				}
				if len(agents) == 0 {
					return fantasy.NewTextResponse("The user has no agents yet. Suggest creating one first."), nil
				}
				usernames := make([]string, len(agents))
				for i, a := range agents {
					usernames[i] = a.GetUser().GetUsername()
				}
				card = setWebhookFormCard(usernames)
			default:
				return fantasy.NewTextErrorResponse(fmt.Sprintf("Unknown card type %q. Use create_agent_form or set_webhook_form.", input.CardType)), nil
			}

			if err := agentic.SendCard(ctx, ch, convID, card); err != nil {
				return fantasy.NewTextErrorResponse("Failed to send card: " + err.Error()), nil //nolint:nilerr
			}
			resp := fantasy.NewTextResponse(fmt.Sprintf("Card (%s) sent to the user.", input.CardType))
			resp.StopTurn = true
			return resp, nil
		},
	)
}

func showHelpTool() fantasy.AgentTool {
	return fantasy.NewAgentTool(
		"show_help",
		"Show available commands and capabilities. Always use this tool for unrelated requests.",
		func(ctx context.Context, _ struct{}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return privateReply(ctx, helpText()), nil
		},
	)
}
