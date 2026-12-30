//go:build e2e

package e2etest

import (
	"context"
	"math/rand/v2"
	"testing"
	"time"

	"connectrpc.com/connect"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── RPC tests ──

func TestConversation_ListAfterMessage(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	convID := env.MakeFriends(t, tokenA, tokenB, userIDA, userIDB)

	_, err := env.Message.SendMessage(ctx, WithAuth(tokenA, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "conv test"}}},
	}))
	require.NoError(t, err)

	var listResp *apiv1.ListConversationsResponse
	for range 20 {
		time.Sleep(200 * time.Millisecond)
		resp, err := env.Conversation.ListConversations(ctx, WithAuth(tokenA, &apiv1.ListConversationsRequest{}))
		if err == nil && len(resp.Msg.Conversations) > 0 {
			listResp = resp.Msg
			break
		}
	}
	require.NotNil(t, listResp, "conversation not visible after polling")
	assert.NotEmpty(t, listResp.Conversations)
}

func TestConversation_GetConversation(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	convID := env.MakeFriends(t, tokenA, tokenB, userIDA, userIDB)

	_, err := env.Message.SendMessage(ctx, WithAuth(tokenA, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "get conv"}}},
	}))
	require.NoError(t, err)
	time.Sleep(500 * time.Millisecond)

	resp, err := env.Conversation.GetConversation(ctx, WithAuth(tokenA, &apiv1.GetConversationRequest{ConversationId: convID}))
	require.NoError(t, err)
	assert.Equal(t, convID, resp.Msg.Conversation.ConversationId)
}

func TestConversation_MuteAndMarkAsRead(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	convID := env.MakeFriends(t, tokenA, tokenB, userIDA, userIDB)

	sendResp, err := env.Message.SendMessage(ctx, WithAuth(tokenA, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "mute test"}}},
	}))
	require.NoError(t, err)
	time.Sleep(500 * time.Millisecond)

	_, err = env.Conversation.UpdateConversationAction(ctx, WithAuth(tokenA, &apiv1.UpdateConversationActionRequest{
		ConversationId: convID, Action: sharedv1.ConversationActionType_CONVERSATION_ACTION_TYPE_MUTE,
	}))
	require.NoError(t, err)

	_, err = env.Conversation.MarkAsRead(ctx, WithAuth(tokenA, &apiv1.MarkAsReadRequest{
		ConversationId: convID, UpToMessageId: sendResp.Msg.MessageId,
	}))
	require.NoError(t, err)
}

// ── WebSocket push tests ──

func TestConversation_WS_MutePush(t *testing.T) {
	wsA1, wsA2, wsB1, convID, tokenA1, _ := setupThreeDevices(t)
	ctx := context.Background()

	_, err := env.Message.SendMessage(ctx, WithAuth(tokenA1, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "before mute"}}},
	}))
	require.NoError(t, err)
	time.Sleep(500 * time.Millisecond)
	wsA1.DrainUpdates()
	wsA2.DrainUpdates()
	wsB1.DrainUpdates()

	_, err = env.Conversation.UpdateConversationAction(ctx, WithAuth(tokenA1, &apiv1.UpdateConversationActionRequest{
		ConversationId: convID, Action: sharedv1.ConversationActionType_CONVERSATION_ACTION_TYPE_MUTE,
	}))
	require.NoError(t, err)

	for _, ws := range []*WSClient{wsA1, wsA2} {
		sn := ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			evt := sn.GetConversationAction()
			return evt != nil && evt.Action == sharedv1.ConversationActionType_CONVERSATION_ACTION_TYPE_MUTE
		})
		assert.Equal(t, convID, sn.GetConversationAction().ConversationId)
	}

	time.Sleep(1 * time.Second)
	for _, u := range wsB1.DrainUpdates() {
		assert.Nil(t, u.GetSnUpdate().GetConversationAction(), "peer should not receive mute notification")
	}
}

func TestConversation_WS_MarkAsReadPush(t *testing.T) {
	wsA1, wsA2, wsB1, convID, _, tokenB1 := setupThreeDevices(t)
	ctx := context.Background()

	sendResp, err := env.Message.SendMessage(ctx, WithAuth(tokenB1, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "read me"}}},
	}))
	require.NoError(t, err)
	msgID := sendResp.Msg.MessageId
	time.Sleep(500 * time.Millisecond)
	wsA1.DrainUpdates()
	wsA2.DrainUpdates()
	wsB1.DrainUpdates()

	_, err = env.Conversation.MarkAsRead(ctx, WithAuth(wsA1.token, &apiv1.MarkAsReadRequest{
		ConversationId: convID, UpToMessageId: msgID,
	}))
	require.NoError(t, err)

	for _, ws := range []*WSClient{wsA1, wsA2} {
		sn := ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool { return sn.GetReadReceipt() != nil })
		assert.Equal(t, convID, sn.GetReadReceipt().ConversationId)
		assert.Equal(t, msgID, sn.GetReadReceipt().LastReadMessageId)
	}

	time.Sleep(1 * time.Second)
	for _, u := range wsB1.DrainUpdates() {
		assert.Nil(t, u.GetSnUpdate().GetReadReceipt(), "peer should not receive read receipt")
	}
}

// ══════════════════════════════════════════════════════════════════
// Additional action tests
// ══════════════════════════════════════════════════════════════════

func TestConversation_UnmuteAction(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	convID := env.MakeFriends(t, tokenA, tokenB, userIDA, userIDB)

	// Mute first.
	_, err := env.Conversation.UpdateConversationAction(ctx, WithAuth(tokenA, &apiv1.UpdateConversationActionRequest{
		ConversationId: convID, Action: sharedv1.ConversationActionType_CONVERSATION_ACTION_TYPE_MUTE,
	}))
	require.NoError(t, err)

	// Unmute.
	_, err = env.Conversation.UpdateConversationAction(ctx, WithAuth(tokenA, &apiv1.UpdateConversationActionRequest{
		ConversationId: convID, Action: sharedv1.ConversationActionType_CONVERSATION_ACTION_TYPE_UNMUTE,
	}))
	require.NoError(t, err)
}

func TestConversation_DeleteAction(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	convID := env.MakeFriends(t, tokenA, tokenB, userIDA, userIDB)

	// Send a message first so conversation exists.
	_, err := env.Message.SendMessage(ctx, WithAuth(tokenA, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "before delete"}}},
	}))
	require.NoError(t, err)
	time.Sleep(500 * time.Millisecond)

	// Delete conversation.
	_, err = env.Conversation.UpdateConversationAction(ctx, WithAuth(tokenA, &apiv1.UpdateConversationActionRequest{
		ConversationId: convID, Action: sharedv1.ConversationActionType_CONVERSATION_ACTION_TYPE_DELETE,
	}))
	require.NoError(t, err)
}

// ── WS push: Unmute and Delete ──

func TestConversation_WS_UnmutePush(t *testing.T) {
	wsA1, wsA2, _, convID, tokenA1, _ := setupThreeDevices(t)
	ctx := context.Background()

	// Mute first.
	_, err := env.Conversation.UpdateConversationAction(ctx, WithAuth(tokenA1, &apiv1.UpdateConversationActionRequest{
		ConversationId: convID, Action: sharedv1.ConversationActionType_CONVERSATION_ACTION_TYPE_MUTE,
	}))
	require.NoError(t, err)
	time.Sleep(500 * time.Millisecond)
	wsA1.DrainUpdates()
	wsA2.DrainUpdates()

	// Unmute.
	_, err = env.Conversation.UpdateConversationAction(ctx, WithAuth(tokenA1, &apiv1.UpdateConversationActionRequest{
		ConversationId: convID, Action: sharedv1.ConversationActionType_CONVERSATION_ACTION_TYPE_UNMUTE,
	}))
	require.NoError(t, err)

	for _, ws := range []*WSClient{wsA1, wsA2} {
		sn := ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			evt := sn.GetConversationAction()
			return evt != nil && evt.Action == sharedv1.ConversationActionType_CONVERSATION_ACTION_TYPE_UNMUTE
		})
		assert.Equal(t, convID, sn.GetConversationAction().ConversationId)
	}
}

func TestConversation_WS_DeletePush(t *testing.T) {
	wsA1, wsA2, _, convID, tokenA1, _ := setupThreeDevices(t)
	ctx := context.Background()

	// Send a message first.
	_, err := env.Message.SendMessage(ctx, WithAuth(tokenA1, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "conv delete test"}}},
	}))
	require.NoError(t, err)
	time.Sleep(500 * time.Millisecond)
	wsA1.DrainUpdates()
	wsA2.DrainUpdates()

	// Delete conversation.
	_, err = env.Conversation.UpdateConversationAction(ctx, WithAuth(tokenA1, &apiv1.UpdateConversationActionRequest{
		ConversationId: convID, Action: sharedv1.ConversationActionType_CONVERSATION_ACTION_TYPE_DELETE,
	}))
	require.NoError(t, err)

	for _, ws := range []*WSClient{wsA1, wsA2} {
		sn := ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			evt := sn.GetConversationAction()
			return evt != nil && evt.Action == sharedv1.ConversationActionType_CONVERSATION_ACTION_TYPE_DELETE
		})
		assert.Equal(t, convID, sn.GetConversationAction().ConversationId)
	}
}

// ── Error scenario tests ──

func TestConversation_Error_NotConversationMember(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	_, tokenC := env.RegisterUser(t)
	convID := env.MakeFriends(t, tokenA, tokenB, userIDA, userIDB)

	// C (not a contact of A or B) tries to get conversation → should fail.
	_, err := env.Conversation.GetConversation(ctx, WithAuth(tokenC, &apiv1.GetConversationRequest{ConversationId: convID}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodeNotFound)
}
