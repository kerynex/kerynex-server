//go:build e2e

package e2etest

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
	"time"

	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const llmTimeout = 30 * time.Second

// setupAgentRootEnv creates a user, connects WS, adds AgentRoot as contact,
// waits for greeting, and returns the agentroot conversation ID.
func setupAgentRootEnv(t *testing.T) (int32, string, *WSClient, int64) {
	t.Helper()
	ctx := context.Background()

	userID, userToken := env.RegisterUser(t)
	ws := ConnectWS(t, env.GatewayWSURL, userToken, fmt.Sprintf("e2e-aroot-%d", userID))
	time.Sleep(300 * time.Millisecond)
	ws.DrainUpdates()

	_, err := env.Contact.AddContact(ctx, WithAuth(userToken, &apiv1.AddContactRequest{
		TargetUserId: agentRootUserID,
	}))
	require.NoError(t, err)

	greeting := ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
		e := sn.GetMessageEnvelope()
		return e != nil && e.SenderId == agentRootUserID
	})
	convID := greeting.GetMessageEnvelope().ConversationId
	t.Logf("agentroot conversation: conv_id=%d", convID)

	// Drain any additional messages from agentroot (e.g. LLM-generated follow-ups).
	time.Sleep(500 * time.Millisecond)
	ws.DrainUpdates()

	return userID, userToken, ws, convID
}

// sendSlashCommand sends a slash command to AgentRoot and waits for a reply
// matching the predicate. Returns the reply text.
func sendSlashCommand(t *testing.T, ctx context.Context, userToken string, ws *WSClient, convID int64, text string, match func(string) bool) string {
	t.Helper()
	sharedMsg, err := env.Message.SendMessage(ctx, WithAuth(userToken, &apiv1.SendMessageRequest{
		ConversationId:  convID,
		ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{
			Type:    sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: text}},
		},
	}))
	require.NoError(t, err)
	shareTest(t, userToken, convID, sharedMsg.Msg.MessageId, agentRootUserID, false)

	sn := ws.WaitForSnUpdate(30*time.Second, func(sn *sharedv1.SnUpdate) bool {
		e := sn.GetMessageEnvelope()
		if e == nil || e.SenderId != agentRootUserID || e.ConversationId != convID {
			return false
		}
		return match(extractText(e.Body))
	})
	return extractText(sn.GetMessageEnvelope().Body)
}

// ── Slash command tests ──

func TestAgentRoot_SlashNewAgent(t *testing.T) {
	ctx := context.Background()
	_, userToken, ws, convID := setupAgentRootEnv(t)

	agentUsername := fmt.Sprintf("ar_bot_%d", rand.Int64N(999999)+1) //nolint:gosec
	reply := sendSlashCommand(t, ctx, userToken, ws, convID,
		fmt.Sprintf("/newagent %s Test Bot", agentUsername),
		func(text string) bool { return strings.Contains(text, "kxa_") },
	)

	assert.Contains(t, reply, "Agent Created", "reply should confirm creation")
	assert.Contains(t, reply, "kxa_", "reply should contain token")
	assert.Contains(t, reply, "Secret Key:", "reply should contain secret key")
}

func TestAgentRoot_SlashMyAgents(t *testing.T) {
	ctx := context.Background()
	_, userToken, ws, convID := setupAgentRootEnv(t)

	agentUsername := fmt.Sprintf("ar_list_%d", rand.Int64N(999999)+1) //nolint:gosec
	sendSlashCommand(t, ctx, userToken, ws, convID,
		fmt.Sprintf("/newagent %s List Bot", agentUsername),
		func(text string) bool { return strings.Contains(text, "kxa_") },
	)

	time.Sleep(500 * time.Millisecond)
	ws.DrainUpdates()

	reply := sendSlashCommand(t, ctx, userToken, ws, convID,
		"/myagents",
		func(text string) bool {
			return strings.Contains(text, "Your Agents") || strings.Contains(text, agentUsername)
		},
	)
	assert.Contains(t, reply, agentUsername, "list should contain created agent")
}

func TestAgentRoot_SlashAgent(t *testing.T) {
	ctx := context.Background()
	_, userToken, ws, convID := setupAgentRootEnv(t)

	agentUsername := fmt.Sprintf("ar_info_%d", rand.Int64N(999999)+1) //nolint:gosec
	sendSlashCommand(t, ctx, userToken, ws, convID,
		fmt.Sprintf("/newagent %s Info Bot", agentUsername),
		func(text string) bool { return strings.Contains(text, "kxa_") },
	)

	time.Sleep(500 * time.Millisecond)
	ws.DrainUpdates()

	reply := sendSlashCommand(t, ctx, userToken, ws, convID,
		fmt.Sprintf("/agent %s", agentUsername),
		func(text string) bool { return strings.Contains(text, "Status:") },
	)
	assert.Contains(t, reply, "Status:", "reply should show status")
	assert.Contains(t, reply, "Delivery:", "reply should show delivery mode")
	assert.Contains(t, reply, "Visibility:", "reply should show visibility")
}

func TestAgentRoot_SlashDeleteAgent(t *testing.T) {
	ctx := context.Background()
	_, userToken, ws, convID := setupAgentRootEnv(t)

	agentUsername := fmt.Sprintf("ar_del_%d", rand.Int64N(999999)+1) //nolint:gosec
	sendSlashCommand(t, ctx, userToken, ws, convID,
		fmt.Sprintf("/newagent %s Delete Bot", agentUsername),
		func(text string) bool { return strings.Contains(text, "kxa_") },
	)

	time.Sleep(500 * time.Millisecond)
	ws.DrainUpdates()

	reply := sendSlashCommand(t, ctx, userToken, ws, convID,
		fmt.Sprintf("/deleteagent %s", agentUsername),
		func(text string) bool { return strings.Contains(text, "deleted") || strings.Contains(text, "Deleted") },
	)
	assert.Contains(t, reply, "has been deleted", "reply should confirm deletion")
}

func TestAgentRoot_SlashToken(t *testing.T) {
	ctx := context.Background()
	_, userToken, ws, convID := setupAgentRootEnv(t)

	agentUsername := fmt.Sprintf("ar_tok_%d", rand.Int64N(999999)+1) //nolint:gosec
	sendSlashCommand(t, ctx, userToken, ws, convID,
		fmt.Sprintf("/newagent %s Token Bot", agentUsername),
		func(text string) bool { return strings.Contains(text, "kxa_") },
	)

	time.Sleep(500 * time.Millisecond)
	ws.DrainUpdates()

	reply := sendSlashCommand(t, ctx, userToken, ws, convID,
		fmt.Sprintf("/token %s", agentUsername),
		func(text string) bool { return strings.Contains(text, "kxa_") },
	)
	assert.Contains(t, reply, "Token regenerated", "reply should confirm regeneration")
	assert.Contains(t, reply, "kxa_", "reply should contain new token")
}

func TestAgentRoot_SlashWebhook(t *testing.T) {
	ctx := context.Background()
	_, userToken, ws, convID := setupAgentRootEnv(t)

	agentUsername := fmt.Sprintf("ar_wh_%d", rand.Int64N(999999)+1) //nolint:gosec
	sendSlashCommand(t, ctx, userToken, ws, convID,
		fmt.Sprintf("/newagent %s Webhook Bot", agentUsername),
		func(text string) bool { return strings.Contains(text, "kxa_") },
	)

	time.Sleep(500 * time.Millisecond)
	ws.DrainUpdates()

	// Set webhook.
	webhookSrv := newTestWebhookServer(t, "")
	t.Cleanup(webhookSrv.close)
	webhookURL := webhookSrv.externalURL()

	reply := sendSlashCommand(t, ctx, userToken, ws, convID,
		fmt.Sprintf("/setwebhook %s %s", agentUsername, webhookURL),
		func(text string) bool { return strings.Contains(text, "Webhook configured") },
	)
	assert.Contains(t, reply, "Webhook configured", "reply should confirm webhook")

	time.Sleep(500 * time.Millisecond)
	ws.DrainUpdates()

	// Delete webhook.
	reply2 := sendSlashCommand(t, ctx, userToken, ws, convID,
		fmt.Sprintf("/deletewebhook %s", agentUsername),
		func(text string) bool {
			return strings.Contains(text, "Delivery stopped") || strings.Contains(text, "stopped")
		},
	)
	assert.Contains(t, reply2, "Delivery stopped", "reply should confirm deletion")
}

func TestAgentRoot_SlashWebSocket(t *testing.T) {
	ctx := context.Background()
	_, userToken, ws, convID := setupAgentRootEnv(t)

	agentUsername := fmt.Sprintf("ar_ws_%d", rand.Int64N(999999)+1) //nolint:gosec
	sendSlashCommand(t, ctx, userToken, ws, convID,
		fmt.Sprintf("/newagent %s WS Bot", agentUsername),
		func(text string) bool { return strings.Contains(text, "kxa_") },
	)

	time.Sleep(500 * time.Millisecond)
	ws.DrainUpdates()

	reply := sendSlashCommand(t, ctx, userToken, ws, convID,
		fmt.Sprintf("/websocket %s", agentUsername),
		func(text string) bool { return strings.Contains(text, "WebSocket") },
	)
	assert.Contains(t, reply, "WebSocket mode enabled", "reply should confirm WS mode")
}

func TestAgentRoot_SlashCommands(t *testing.T) {
	ctx := context.Background()
	_, userToken, ws, convID := setupAgentRootEnv(t)

	agentUsername := fmt.Sprintf("ar_cmd_%d", rand.Int64N(999999)+1) //nolint:gosec
	sendSlashCommand(t, ctx, userToken, ws, convID,
		fmt.Sprintf("/newagent %s Cmd Bot", agentUsername),
		func(text string) bool { return strings.Contains(text, "kxa_") },
	)

	time.Sleep(500 * time.Millisecond)
	ws.DrainUpdates()

	// Set commands.
	reply := sendSlashCommand(t, ctx, userToken, ws, convID,
		fmt.Sprintf("/setcommands %s help:Show_help weather:Get_weather", agentUsername),
		func(text string) bool { return strings.Contains(text, "commands registered") },
	)
	assert.Contains(t, reply, "commands registered", "reply should confirm commands set")

	time.Sleep(500 * time.Millisecond)
	ws.DrainUpdates()

	// Add a command.
	reply2 := sendSlashCommand(t, ctx, userToken, ws, convID,
		fmt.Sprintf("/addcommand %s translate:Translate_text", agentUsername),
		func(text string) bool { return strings.Contains(text, "added") },
	)
	assert.Contains(t, reply2, "added", "reply should confirm command added")

	time.Sleep(500 * time.Millisecond)
	ws.DrainUpdates()

	// Remove a command.
	reply3 := sendSlashCommand(t, ctx, userToken, ws, convID,
		fmt.Sprintf("/removecommand %s weather", agentUsername),
		func(text string) bool { return strings.Contains(text, "removed") },
	)
	assert.Contains(t, reply3, "removed", "reply should confirm command removed")
}

func TestAgentRoot_SlashMiniApp(t *testing.T) {
	ctx := context.Background()
	_, userToken, ws, convID := setupAgentRootEnv(t)

	agentUsername := fmt.Sprintf("ar_ma_%d", rand.Int64N(999999)+1) //nolint:gosec
	sendSlashCommand(t, ctx, userToken, ws, convID,
		fmt.Sprintf("/newagent %s MiniApp Bot", agentUsername),
		func(text string) bool { return strings.Contains(text, "kxa_") },
	)

	time.Sleep(500 * time.Millisecond)
	ws.DrainUpdates()

	// Set miniapp.
	reply := sendSlashCommand(t, ctx, userToken, ws, convID,
		fmt.Sprintf("/setminiapp %s https://example.com/app", agentUsername),
		func(text string) bool { return strings.Contains(text, "Mini App configured") },
	)
	assert.Contains(t, reply, "Mini App configured", "reply should confirm miniapp set")

	time.Sleep(500 * time.Millisecond)
	ws.DrainUpdates()

	// Remove miniapp.
	reply2 := sendSlashCommand(t, ctx, userToken, ws, convID,
		fmt.Sprintf("/removeminiapp %s", agentUsername),
		func(text string) bool { return strings.Contains(text, "Mini App removed") },
	)
	assert.Contains(t, reply2, "Mini App removed", "reply should confirm miniapp removed")
}

func TestAgentRoot_SlashHelp(t *testing.T) {
	ctx := context.Background()
	_, userToken, ws, convID := setupAgentRootEnv(t)

	reply := sendSlashCommand(t, ctx, userToken, ws, convID,
		"/help",
		func(text string) bool { return strings.Contains(text, "AgentRoot Commands") },
	)
	assert.Contains(t, reply, "AgentRoot Commands", "help should list commands")
	assert.Contains(t, reply, "/newagent", "help should list /newagent")
	assert.Contains(t, reply, "/myagents", "help should list /myagents")
}

// ── LLM tests ──

func TestAgentRoot_LLM_CreateAgent(t *testing.T) {
	if os.Getenv("KERYNEX_E2E_LLM") != "1" {
		t.Skip("set KERYNEX_E2E_LLM=1 with a configured model provider")
	}
	ctx := context.Background()
	_, userToken, ws, convID := setupAgentRootEnv(t)

	agentUsername := fmt.Sprintf("llm_bot_%d", rand.Int64N(999999)+1) //nolint:gosec
	sharedMsg, err := env.Message.SendMessage(ctx, WithAuth(userToken, &apiv1.SendMessageRequest{
		ConversationId:  convID,
		ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{
			Type:    sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: fmt.Sprintf("I want to create a bot called %s with display name LLM Bot", agentUsername)}},
		},
	}))
	require.NoError(t, err)
	shareTest(t, userToken, convID, sharedMsg.Msg.MessageId, agentRootUserID, false)

	sn := ws.TryWaitForSnUpdate(llmTimeout, func(sn *sharedv1.SnUpdate) bool {
		e := sn.GetMessageEnvelope()
		if e == nil || e.SenderId != agentRootUserID || e.ConversationId != convID {
			return false
		}
		return strings.Contains(extractText(e.Body), "kxa_")
	})
	require.NotNil(t, sn, "timeout waiting for LLM to create agent")
	// Verify persistence and ownership without logging the credential card.
	sendSlashCommand(t, ctx, userToken, ws, convID, "/myagents", func(text string) bool {
		return strings.Contains(text, agentUsername)
	})
	sendSlashCommand(t, ctx, userToken, ws, convID, "Regenerate the API token for @"+agentUsername, func(text string) bool {
		return strings.Contains(text, "Token regenerated for @"+agentUsername) && strings.Contains(text, "kxa_")
	})
	// Exercise the next turn using the same model memory.
	sendSlashCommand(t, ctx, userToken, ws, convID, "List all my agents", func(text string) bool {
		return strings.Contains(text, agentUsername) && !strings.Contains(text, "kxa_")
	})
}

func TestAgentRoot_LLM_ListAgents(t *testing.T) {
	if os.Getenv("KERYNEX_E2E_LLM") != "1" {
		t.Skip("set KERYNEX_E2E_LLM=1 with a configured model provider")
	}
	ctx := context.Background()
	_, userToken, ws, convID := setupAgentRootEnv(t)

	// Create an agent first via slash command.
	agentUsername := fmt.Sprintf("llm_list_%d", rand.Int64N(999999)+1) //nolint:gosec
	sendSlashCommand(t, ctx, userToken, ws, convID,
		fmt.Sprintf("/newagent %s List Bot", agentUsername),
		func(text string) bool { return strings.Contains(text, "kxa_") },
	)

	time.Sleep(500 * time.Millisecond)
	ws.DrainUpdates()

	sharedMsg, err := env.Message.SendMessage(ctx, WithAuth(userToken, &apiv1.SendMessageRequest{
		ConversationId:  convID,
		ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{
			Type:    sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "Show me all my bots"}},
		},
	}))
	require.NoError(t, err)
	shareTest(t, userToken, convID, sharedMsg.Msg.MessageId, agentRootUserID, false)

	sn := ws.TryWaitForSnUpdate(llmTimeout, func(sn *sharedv1.SnUpdate) bool {
		e := sn.GetMessageEnvelope()
		if e == nil || e.SenderId != agentRootUserID || e.ConversationId != convID {
			return false
		}
		return strings.Contains(extractText(e.Body), agentUsername)
	})
	require.NotNil(t, sn, "timeout waiting for LLM to list agents")
}

func TestAgentRoot_LLM_HelpFallback(t *testing.T) {
	if os.Getenv("KERYNEX_E2E_LLM") != "1" {
		t.Skip("set KERYNEX_E2E_LLM=1 with a configured model provider")
	}
	ctx := context.Background()
	_, userToken, ws, convID := setupAgentRootEnv(t)

	sharedMsg, err := env.Message.SendMessage(ctx, WithAuth(userToken, &apiv1.SendMessageRequest{
		ConversationId:  convID,
		ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{
			Type:    sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "What's the weather like today?"}},
		},
	}))
	require.NoError(t, err)
	shareTest(t, userToken, convID, sharedMsg.Msg.MessageId, agentRootUserID, false)

	sn := ws.TryWaitForSnUpdate(llmTimeout, func(sn *sharedv1.SnUpdate) bool {
		e := sn.GetMessageEnvelope()
		if e == nil || e.SenderId != agentRootUserID || e.ConversationId != convID {
			return false
		}
		return strings.Contains(extractText(e.Body), "AgentRoot Commands")
	})
	require.NotNil(t, sn, "timeout waiting for LLM help fallback")
}
