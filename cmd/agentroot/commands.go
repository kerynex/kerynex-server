package main

import (
	"context"
	"fmt"
	"strings"

	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-x/agentic"
	"github.com/kerynex/kerynex-x/kxlog"
	"go.uber.org/zap"
)

// newCommands returns the slash commands registered with the router.
func newCommands(platform *PlatformClient) []agentic.Command {
	return []agentic.Command{
		{Name: "newagent", Description: "Create a new agent: /newagent <username> <display_name>",
			Handler: cmdNewAgentHandler(platform)},
		{Name: "myagents", Description: "List your agents",
			Handler: cmdMyAgentsHandler(platform)},
		{Name: "agent", Description: "View agent details: /agent <agent_username>",
			Handler: cmdAgentHandler(platform)},
		{Name: "deleteagent", Description: "Delete an agent: /deleteagent <agent_username>",
			Handler: cmdDeleteAgentHandler(platform)},
		{Name: "token", Description: "Regenerate agent token: /token <agent_username>",
			Handler: cmdTokenHandler(platform)},
		{Name: "setwebhook", Description: "Set webhook URL: /setwebhook <agent_username> <url>",
			Handler: cmdSetWebhookHandler(platform)},
		{Name: "deletewebhook", Description: "Remove webhook: /deletewebhook <agent_username>",
			Handler: cmdDeleteWebhookHandler(platform)},
		{Name: "websocket", Description: "Enable WebSocket mode: /websocket <agent_username>",
			Handler: cmdWebSocketHandler(platform)},
		{Name: "setcommands", Description: "Replace all commands: /setcommands <username> [cmd:desc] ...",
			Handler: cmdSetCommandsHandler(platform)},
		{Name: "addcommand", Description: "Add a command: /addcommand <username> <cmd:description>",
			Handler: cmdAddCommandHandler(platform)},
		{Name: "removecommand", Description: "Remove a command: /removecommand <username> <cmd>",
			Handler: cmdRemoveCommandHandler(platform)},
		{Name: "setvisibility", Description: "Set agent visibility: /setvisibility <agent_username> <public|private>",
			Handler: cmdSetVisibilityHandler(platform)},
		{Name: "setminiapp", Description: "Set Mini App URL: /setminiapp <agent_username> <url>",
			Handler: cmdSetMiniAppHandler(platform)},
		{Name: "removeminiapp", Description: "Remove Mini App: /removeminiapp <agent_username>",
			Handler: cmdRemoveMiniAppHandler(platform)},
		{Name: "clear", Description: "Clear conversation history and start fresh",
			Handler: cmdClearHandler()},
		{Name: "help", Description: "Show available commands",
			Handler: cmdHelpHandler()},
	}
}

// AgentRootCommands returns the slash command definitions for
// registration via InitAgentRoot (admin CLI).
func AgentRootCommands() []*sharedv1.AgentCommandInfo {
	return []*sharedv1.AgentCommandInfo{
		{Command: "newagent", Description: "Create a new agent: /newagent <username> <display_name>"},
		{Command: "myagents", Description: "List your agents"},
		{Command: "agent", Description: "View agent details: /agent <agent_username>"},
		{Command: "deleteagent", Description: "Delete an agent: /deleteagent <agent_username>"},
		{Command: "token", Description: "Regenerate agent token: /token <agent_username>"},
		{Command: "setwebhook", Description: "Set webhook URL: /setwebhook <agent_username> <url>"},
		{Command: "deletewebhook", Description: "Remove webhook: /deletewebhook <agent_username>"},
		{Command: "websocket", Description: "Enable WebSocket mode: /websocket <agent_username>"},
		{Command: "setcommands", Description: "Replace all commands: /setcommands <username> [cmd:desc] ..."},
		{Command: "addcommand", Description: "Add a command: /addcommand <username> <cmd:description>"},
		{Command: "removecommand", Description: "Remove a command: /removecommand <username> <cmd>"},
		{Command: "setvisibility", Description: "Set agent visibility: /setvisibility <agent_username> <public|private>"},
		{Command: "setminiapp", Description: "Set Mini App URL: /setminiapp <agent_username> <url>"},
		{Command: "removeminiapp", Description: "Remove Mini App: /removeminiapp <agent_username>"},
		{Command: "clear", Description: "Clear conversation history and start fresh"},
		{Command: "help", Description: "Show available commands"},
	}
}

func helpText() string {
	var b strings.Builder
	b.WriteString("**AgentRoot Commands**\n\n")
	for _, cmd := range AgentRootCommands() {
		fmt.Fprintf(&b, "- `/%s` — %s\n", cmd.Command, cmd.Description)
	}
	return b.String()
}

// parseArgs extracts the arguments after the slash command name.
func parseArgs(text string) []string {
	parts := strings.Fields(text)
	if len(parts) <= 1 {
		return nil
	}
	return parts[1:]
}

func cmdNewAgentHandler(platform *PlatformClient) agentic.Handler {
	return func(ctx context.Context, update *agentic.IncomingUpdate) error {
		args := parseArgs(update.Text)
		if len(args) < 2 {
			return agentic.SendText(ctx, update.Channel, update.ConversationID,
				"Usage: `/newagent <username> <display_name>`\n\nExample: `/newagent weather_bot Weather Bot`")
		}
		username := args[0]
		name := strings.Join(args[1:], " ")

		resp, err := platform.CreateAgent(ctx, update.UserID, username, name, "")
		if err != nil {
			return sendError(ctx, update, err)
		}

		u := resp.GetProfile().GetUser()
		card := agentCreatedCard(
			u.GetNickname(), u.GetUsername(), u.GetUserId(),
			resp.GetToken(), resp.GetSecretKey(),
		)
		return agentic.SendAdaptiveCard(ctx, update.Channel, update.ConversationID, card)
	}
}

func cmdMyAgentsHandler(platform *PlatformClient) agentic.Handler {
	return func(ctx context.Context, update *agentic.IncomingUpdate) error {
		agents, err := platform.ListMyAgents(ctx, update.UserID)
		if err != nil {
			return sendError(ctx, update, err)
		}
		if len(agents) == 0 {
			return agentic.SendText(ctx, update.Channel, update.ConversationID,
				"You have no agents. Create one with `/newagent <username> <name>`.")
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
		return agentic.SendText(ctx, update.Channel, update.ConversationID, b.String())
	}
}

func cmdAgentHandler(platform *PlatformClient) agentic.Handler {
	return func(ctx context.Context, update *agentic.IncomingUpdate) error {
		args := parseArgs(update.Text)
		if len(args) < 1 {
			return agentic.SendText(ctx, update.Channel, update.ConversationID,
				"Usage: `/agent <agent_username>`")
		}
		resp, err := platform.GetAgent(ctx, update.UserID, args[0])
		if err != nil {
			return sendError(ctx, update, err)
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
		return agentic.SendText(ctx, update.Channel, update.ConversationID, b.String())
	}
}

func cmdDeleteAgentHandler(platform *PlatformClient) agentic.Handler {
	return func(ctx context.Context, update *agentic.IncomingUpdate) error {
		args := parseArgs(update.Text)
		if len(args) < 1 {
			return agentic.SendText(ctx, update.Channel, update.ConversationID,
				"Usage: `/deleteagent <agent_username>`")
		}
		if err := platform.DeleteAgent(ctx, update.UserID, args[0]); err != nil {
			return sendError(ctx, update, err)
		}
		return agentic.SendText(ctx, update.Channel, update.ConversationID,
			fmt.Sprintf("Agent @%s has been deleted.", args[0]))
	}
}

func cmdTokenHandler(platform *PlatformClient) agentic.Handler {
	return func(ctx context.Context, update *agentic.IncomingUpdate) error {
		args := parseArgs(update.Text)
		if len(args) < 1 {
			return agentic.SendText(ctx, update.Channel, update.ConversationID,
				"Usage: `/token <agent_username>`")
		}
		token, err := platform.RegenerateToken(ctx, update.UserID, args[0])
		if err != nil {
			return sendError(ctx, update, err)
		}
		return agentic.SendText(ctx, update.Channel, update.ConversationID,
			fmt.Sprintf("Token regenerated for @%s\n\n**New Token:** `%s`\n\nThe old token is now invalid.", args[0], token))
	}
}

func cmdSetWebhookHandler(platform *PlatformClient) agentic.Handler {
	return func(ctx context.Context, update *agentic.IncomingUpdate) error {
		args := parseArgs(update.Text)
		if len(args) < 2 {
			return agentic.SendText(ctx, update.Channel, update.ConversationID,
				"Usage: `/setwebhook <agent_username> <url>`")
		}
		if err := platform.SetDeliveryConfig(ctx, update.UserID, args[0], sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBHOOK, args[1]); err != nil {
			return sendError(ctx, update, err)
		}
		return agentic.SendText(ctx, update.Channel, update.ConversationID,
			fmt.Sprintf("Webhook configured for @%s\n\n**URL:** %s\n\nUse the agent's secret key to verify webhook signatures (X-Kerynex-Signature header).", args[0], args[1]))
	}
}

func cmdDeleteWebhookHandler(platform *PlatformClient) agentic.Handler {
	return func(ctx context.Context, update *agentic.IncomingUpdate) error {
		args := parseArgs(update.Text)
		if len(args) < 1 {
			return agentic.SendText(ctx, update.Channel, update.ConversationID,
				"Usage: `/deletewebhook <agent_username>`")
		}
		if err := platform.SetDeliveryConfig(ctx, update.UserID, args[0], sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_UNSPECIFIED, ""); err != nil {
			return sendError(ctx, update, err)
		}
		return agentic.SendText(ctx, update.Channel, update.ConversationID,
			fmt.Sprintf("Delivery stopped for @%s. Configure a webhook or enable WebSocket to resume.", args[0]))
	}
}

func cmdWebSocketHandler(platform *PlatformClient) agentic.Handler {
	return func(ctx context.Context, update *agentic.IncomingUpdate) error {
		args := parseArgs(update.Text)
		if len(args) < 1 {
			return agentic.SendText(ctx, update.Channel, update.ConversationID,
				"Usage: `/websocket <agent_username>`")
		}
		if err := platform.SetDeliveryConfig(ctx, update.UserID, args[0], sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBSOCKET, ""); err != nil {
			return sendError(ctx, update, err)
		}
		return agentic.SendText(ctx, update.Channel, update.ConversationID,
			fmt.Sprintf("WebSocket mode enabled for @%s. Connect to /ws to receive events.", args[0]))
	}
}

func cmdSetCommandsHandler(platform *PlatformClient) agentic.Handler {
	return func(ctx context.Context, update *agentic.IncomingUpdate) error {
		args := parseArgs(update.Text)
		if len(args) < 1 {
			return agentic.SendText(ctx, update.Channel, update.ConversationID,
				"Usage: `/setcommands <agent_username> [cmd:description ...]`\n\n"+
					"Example: `/setcommands my_bot help:Show_help weather:Get_weather`\n"+
					"Use underscores for spaces in descriptions.\n\n"+
					"Omit commands to clear all: `/setcommands my_bot`")
		}
		username := args[0]

		var commands []*sharedv1.AgentCommandInfo
		for _, arg := range args[1:] {
			parts := strings.SplitN(arg, ":", 2)
			if len(parts) != 2 {
				return agentic.SendText(ctx, update.Channel, update.ConversationID,
					fmt.Sprintf("Invalid format `%s`. Use `command:description` (underscores for spaces).", arg))
			}
			commands = append(commands, &sharedv1.AgentCommandInfo{
				Command:     parts[0],
				Description: strings.ReplaceAll(parts[1], "_", " "),
			})
		}

		if err := platform.SetCommands(ctx, update.UserID, username, commands); err != nil {
			return sendError(ctx, update, err)
		}
		if len(commands) == 0 {
			return agentic.SendText(ctx, update.Channel, update.ConversationID,
				fmt.Sprintf("All commands cleared for @%s.", username))
		}
		return agentic.SendText(ctx, update.Channel, update.ConversationID,
			fmt.Sprintf("%d commands registered for @%s.", len(commands), username))
	}
}

func cmdAddCommandHandler(platform *PlatformClient) agentic.Handler {
	return func(ctx context.Context, update *agentic.IncomingUpdate) error {
		args := parseArgs(update.Text)
		if len(args) < 2 {
			return agentic.SendText(ctx, update.Channel, update.ConversationID,
				"Usage: `/addcommand <agent_username> <command:description>`\n\n"+
					"Example: `/addcommand my_bot weather:Get_weather_update`\n"+
					"Use underscores for spaces in descriptions.")
		}
		username := args[0]
		parts := strings.SplitN(args[1], ":", 2)
		if len(parts) != 2 {
			return agentic.SendText(ctx, update.Channel, update.ConversationID,
				fmt.Sprintf("Invalid format `%s`. Use `command:description`.", args[1]))
		}
		cmdName := parts[0]
		desc := strings.ReplaceAll(parts[1], "_", " ")

		if err := platform.AddCommand(ctx, update.UserID, username, cmdName, desc); err != nil {
			return sendError(ctx, update, err)
		}
		return agentic.SendText(ctx, update.Channel, update.ConversationID,
			fmt.Sprintf("Command `/%s` added for @%s.", cmdName, username))
	}
}

func cmdRemoveCommandHandler(platform *PlatformClient) agentic.Handler {
	return func(ctx context.Context, update *agentic.IncomingUpdate) error {
		args := parseArgs(update.Text)
		if len(args) < 2 {
			return agentic.SendText(ctx, update.Channel, update.ConversationID,
				"Usage: `/removecommand <agent_username> <command>`\n\n"+
					"Example: `/removecommand my_bot weather`")
		}
		username := args[0]
		cmdName := args[1]

		if err := platform.RemoveCommand(ctx, update.UserID, username, cmdName); err != nil {
			return sendError(ctx, update, err)
		}
		return agentic.SendText(ctx, update.Channel, update.ConversationID,
			fmt.Sprintf("Command `/%s` removed from @%s.", cmdName, username))
	}
}

func cmdSetVisibilityHandler(platform *PlatformClient) agentic.Handler {
	return func(ctx context.Context, update *agentic.IncomingUpdate) error {
		args := parseArgs(update.Text)
		if len(args) < 2 {
			return agentic.SendText(ctx, update.Channel, update.ConversationID,
				"Usage: `/setvisibility <agent_username> <public|private>`")
		}
		username, visStr := args[0], strings.ToLower(args[1])
		var vis sharedv1.AgentVisibility
		switch visStr {
		case "public":
			vis = sharedv1.AgentVisibility_AGENT_VISIBILITY_PUBLIC
		case "private":
			vis = sharedv1.AgentVisibility_AGENT_VISIBILITY_PRIVATE
		default:
			return agentic.SendText(ctx, update.Channel, update.ConversationID,
				"Invalid visibility. Use `public` or `private`.")
		}
		if err := platform.SetVisibility(ctx, update.UserID, username, vis); err != nil {
			return sendError(ctx, update, err)
		}
		return agentic.SendText(ctx, update.Channel, update.ConversationID,
			fmt.Sprintf("Visibility for @%s set to **%s**.", username, visStr))
	}
}

func cmdSetMiniAppHandler(platform *PlatformClient) agentic.Handler {
	return func(ctx context.Context, update *agentic.IncomingUpdate) error {
		args := parseArgs(update.Text)
		if len(args) < 2 {
			return agentic.SendText(ctx, update.Channel, update.ConversationID,
				"Usage: `/setminiapp <agent_username> <url>`")
		}
		username, url := args[0], args[1]
		if err := platform.SetMiniApp(ctx, update.UserID, username, true, url, nil, 0); err != nil {
			return sendError(ctx, update, err)
		}
		return agentic.SendText(ctx, update.Channel, update.ConversationID,
			fmt.Sprintf("Mini App configured for @%s\n\n**URL:** %s", username, url))
	}
}

func cmdRemoveMiniAppHandler(platform *PlatformClient) agentic.Handler {
	return func(ctx context.Context, update *agentic.IncomingUpdate) error {
		args := parseArgs(update.Text)
		if len(args) < 1 {
			return agentic.SendText(ctx, update.Channel, update.ConversationID,
				"Usage: `/removeminiapp <agent_username>`")
		}
		if err := platform.SetMiniApp(ctx, update.UserID, args[0], false, "", nil, 0); err != nil {
			return sendError(ctx, update, err)
		}
		return agentic.SendText(ctx, update.Channel, update.ConversationID,
			fmt.Sprintf("Mini App removed for @%s.", args[0]))
	}
}

func cmdClearHandler() agentic.Handler {
	return func(ctx context.Context, update *agentic.IncomingUpdate) error {
		mem := agentic.MemoryFromContext(ctx)
		if mem == nil {
			return agentic.SendText(ctx, update.Channel, update.ConversationID,
				"Memory is not available, cannot clear context.")
		}
		convID := agentic.ConversationIDFromContext(ctx)
		if convID == 0 {
			return agentic.SendText(ctx, update.Channel, update.ConversationID,
				"No conversation context available.")
		}

		key := agentic.MemoryKey{
			AgentID:        agentic.AgentIDFromContext(ctx),
			UserID:         update.UserID,
			ConversationID: convID,
		}
		if err := mem.Clear(ctx, key); err != nil {
			return sendError(ctx, update, err)
		}
		agentic.MarkContextCleared(ctx)

		return agentic.SendText(ctx, update.Channel, update.ConversationID,
			"Conversation history cleared. Starting fresh!")
	}
}

func cmdHelpHandler() agentic.Handler {
	return func(ctx context.Context, update *agentic.IncomingUpdate) error {
		return agentic.SendText(ctx, update.Channel, update.ConversationID, helpText())
	}
}

func sendError(ctx context.Context, update *agentic.IncomingUpdate, err error) error {
	kxlog.Warn("command failed",
		zap.Int32("user_id", update.UserID),
		zap.Error(err),
	)
	return agentic.SendText(ctx, update.Channel, update.ConversationID,
		fmt.Sprintf("Error: %s", err.Error()))
}
