//go:build e2e

package e2etest

import (
	"context"
	"math/rand/v2"
	"testing"
	"time"

	"connectrpc.com/connect"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── RPC tests ──

func TestMessage_SendAndGet(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	convID := env.MakeFriends(t, tokenA, tokenB, userIDA, userIDB)

	sendResp, err := env.Message.SendMessage(ctx, WithAuth(tokenA, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "hello e2e"}}},
	}))
	require.NoError(t, err)
	msgID := sendResp.Msg.MessageId
	assert.Positive(t, msgID)

	// Poll until Sync persists the message.
	var getResp *apiv1.GetMessageResponse
	for range 20 {
		time.Sleep(200 * time.Millisecond)
		resp, err := env.Message.GetMessage(ctx, WithAuth(tokenA, &apiv1.GetMessageRequest{ConversationId: convID, MessageId: msgID}))
		if err == nil {
			getResp = resp.Msg
			break
		}
	}
	require.NotNil(t, getResp, "message not persisted after polling")
	assert.Equal(t, "hello e2e", getResp.Message.Body.GetText().Text)
	assert.Equal(t, userIDA, getResp.Message.SenderId)
}

func TestMessage_History(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	convID := env.MakeFriends(t, tokenA, tokenB, userIDA, userIDB)

	for i := range 3 {
		_, err := env.Message.SendMessage(ctx, WithAuth(tokenA, &apiv1.SendMessageRequest{
			ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
			Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "msg " + string(rune('A'+i))}}},
		}))
		require.NoError(t, err)
	}
	time.Sleep(500 * time.Millisecond)

	histResp, err := env.Message.GetMessageHistory(ctx, WithAuth(tokenA, &apiv1.GetMessageHistoryRequest{ConversationId: convID, Limit: 50}))
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(histResp.Msg.Messages), 3)
}

func TestMessage_Edit(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	convID := env.MakeFriends(t, tokenA, tokenB, userIDA, userIDB)

	sendResp, err := env.Message.SendMessage(ctx, WithAuth(tokenA, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "original"}}},
	}))
	require.NoError(t, err)

	time.Sleep(500 * time.Millisecond) // wait for Sync to persist

	editResp, err := env.Message.EditMessage(ctx, WithAuth(tokenA, &apiv1.EditMessageRequest{
		ConversationId: convID, MessageId: sendResp.Msg.MessageId,
		NewBody: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "edited"}}},
	}))
	require.NoError(t, err)
	assert.Positive(t, editResp.Msg.UpdatedAt)
}

func TestMessage_Recall(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	convID := env.MakeFriends(t, tokenA, tokenB, userIDA, userIDB)

	sendResp, err := env.Message.SendMessage(ctx, WithAuth(tokenA, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "to recall"}}},
	}))
	require.NoError(t, err)

	time.Sleep(500 * time.Millisecond) // wait for Sync to persist

	_, err = env.Message.RecallMessage(ctx, WithAuth(tokenA, &apiv1.RecallMessageRequest{ConversationId: convID, MessageId: sendResp.Msg.MessageId}))
	require.NoError(t, err)
	// A queued recall must hide the source before asynchronous persistence.
	hits, err := env.Workspace.FindSources(ctx, WithAuth(tokenB, &apiv1.FindSourcesRequest{ConversationId: convID, Query: "to recall"}))
	require.NoError(t, err)
	require.Empty(t, hits.Msg.Hits)
	current, err := env.Message.GetMessage(ctx, WithAuth(tokenB, &apiv1.GetMessageRequest{ConversationId: convID, MessageId: sendResp.Msg.MessageId}))
	require.NoError(t, err)
	require.NotNil(t, current.Msg.Message.Body.GetRecalled())
}

func TestMessage_DeleteMessages(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	convID := env.MakeFriends(t, tokenA, tokenB, userIDA, userIDB)

	sendResp, err := env.Message.SendMessage(ctx, WithAuth(tokenA, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "to delete"}}},
	}))
	require.NoError(t, err)

	delResp, err := env.Message.DeleteMessages(ctx, WithAuth(tokenA, &apiv1.DeleteMessagesRequest{ConversationId: convID, MessageIds: []int64{sendResp.Msg.MessageId}}))
	require.NoError(t, err)
	assert.Equal(t, int32(1), delResp.Msg.DeletedCount)
}

func TestMessage_DeleteHistory(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	convID := env.MakeFriends(t, tokenA, tokenB, userIDA, userIDB)

	sendResp, err := env.Message.SendMessage(ctx, WithAuth(tokenA, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "history"}}},
	}))
	require.NoError(t, err)

	_, err = env.Message.DeleteHistory(ctx, WithAuth(tokenA, &apiv1.DeleteHistoryRequest{ConversationId: convID, UpToMessageId: sendResp.Msg.MessageId}))
	require.NoError(t, err)
}

// ── Error scenario tests ──

func TestMessage_Error_NotMessageSender_Edit(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	convID := env.MakeFriends(t, tokenA, tokenB, userIDA, userIDB)

	// A sends a message.
	sendResp, err := env.Message.SendMessage(ctx, WithAuth(tokenA, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "A's message"}}},
	}))
	require.NoError(t, err)
	time.Sleep(500 * time.Millisecond)

	// B tries to edit A's message → should fail with NOT_MESSAGE_SENDER.
	_, err = env.Message.EditMessage(ctx, WithAuth(tokenB, &apiv1.EditMessageRequest{
		ConversationId: convID, MessageId: sendResp.Msg.MessageId,
		NewBody: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "hacked"}}},
	}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodePermissionDenied)
}

func TestMessage_Error_NotMessageSender_Recall(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	convID := env.MakeFriends(t, tokenA, tokenB, userIDA, userIDB)

	sendResp, err := env.Message.SendMessage(ctx, WithAuth(tokenA, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "A's message"}}},
	}))
	require.NoError(t, err)
	time.Sleep(500 * time.Millisecond)

	// B tries to recall A's message → should fail.
	_, err = env.Message.RecallMessage(ctx, WithAuth(tokenB, &apiv1.RecallMessageRequest{
		ConversationId: convID, MessageId: sendResp.Msg.MessageId,
	}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodePermissionDenied)
}

func TestMessage_Error_RecallAlreadyRecalled(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	convID := env.MakeFriends(t, tokenA, tokenB, userIDA, userIDB)

	sendResp, err := env.Message.SendMessage(ctx, WithAuth(tokenA, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "to recall twice"}}},
	}))
	require.NoError(t, err)
	time.Sleep(500 * time.Millisecond)

	_, err = env.Message.RecallMessage(ctx, WithAuth(tokenA, &apiv1.RecallMessageRequest{
		ConversationId: convID, MessageId: sendResp.Msg.MessageId,
	}))
	require.NoError(t, err)

	// Recall again → should fail with MESSAGE_ALREADY_RECALLED.
	_, err = env.Message.RecallMessage(ctx, WithAuth(tokenA, &apiv1.RecallMessageRequest{
		ConversationId: convID, MessageId: sendResp.Msg.MessageId,
	}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodeFailedPrecondition)
}

func TestMessage_Error_EditRecalledMessage(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	convID := env.MakeFriends(t, tokenA, tokenB, userIDA, userIDB)

	sendResp, err := env.Message.SendMessage(ctx, WithAuth(tokenA, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "to recall then edit"}}},
	}))
	require.NoError(t, err)
	time.Sleep(500 * time.Millisecond)

	_, err = env.Message.RecallMessage(ctx, WithAuth(tokenA, &apiv1.RecallMessageRequest{
		ConversationId: convID, MessageId: sendResp.Msg.MessageId,
	}))
	require.NoError(t, err)

	// Edit recalled message → should fail.
	_, err = env.Message.EditMessage(ctx, WithAuth(tokenA, &apiv1.EditMessageRequest{
		ConversationId: convID, MessageId: sendResp.Msg.MessageId,
		NewBody: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "edited"}}},
	}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodeFailedPrecondition)
}

func TestMessage_Error_EditTypeMismatch(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	convID := env.MakeFriends(t, tokenA, tokenB, userIDA, userIDB)

	sendResp, err := env.Message.SendMessage(ctx, WithAuth(tokenA, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "text msg"}}},
	}))
	require.NoError(t, err)
	time.Sleep(500 * time.Millisecond)

	// Edit with different type (IMAGE) → should fail with MESSAGE_TYPE_MISMATCH.
	_, err = env.Message.EditMessage(ctx, WithAuth(tokenA, &apiv1.EditMessageRequest{
		ConversationId: convID, MessageId: sendResp.Msg.MessageId,
		NewBody: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_IMAGE,
			Content: &sharedv1.MessageBody_Image{Image: &sharedv1.ImageContent{FileId: "fake"}}},
	}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodeInvalidArgument)
}

func TestMessage_Error_SendBlocked(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	convID := env.MakeFriends(t, tokenA, tokenB, userIDA, userIDB)

	// B blocks A.
	_, err := env.Contact.BlockUser(ctx, WithAuth(tokenB, &apiv1.BlockUserRequest{TargetUserId: userIDA}))
	require.NoError(t, err)

	// A tries to send message → should fail with SEND_BLOCKED.
	_, err = env.Message.SendMessage(ctx, WithAuth(tokenA, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "blocked"}}},
	}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodePermissionDenied)
}

func TestMessage_Error_NotConversationMember(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	_, tokenC := env.RegisterUser(t)
	convID := env.MakeFriends(t, tokenA, tokenB, userIDA, userIDB)

	// C (not in conversation) tries to send message.
	_, err := env.Message.SendMessage(ctx, WithAuth(tokenC, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "intruder"}}},
	}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodePermissionDenied)
}

// TestMessage_UserSendCardType verifies that users CAN send CARD type
// messages (allowed since Mini App sharing requires it).
func TestMessage_UserSendCardType(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	convID := env.MakeFriends(t, tokenA, tokenB, userIDA, userIDB)

	// User sends CARD type → should succeed (allowed for Action.OpenMiniApp sharing).
	_, err := env.Message.SendMessage(ctx, WithAuth(tokenA, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_CARD,
			Content: &sharedv1.MessageBody_Card{Card: &sharedv1.CardContent{CardJson: `{"type":"AdaptiveCard","version":"1.5","body":[{"type":"TextBlock","text":"test"}]}`, FallbackText: "test"}}},
	}))
	require.NoError(t, err)
}

// ── WS push: DeleteHistory multi-device ──

func TestMessage_WS_DeleteHistoryPush(t *testing.T) {
	wsA1, wsA2, _, convID, tokenA1, _ := setupThreeDevices(t)
	ctx := context.Background()

	sendResp, err := env.Message.SendMessage(ctx, WithAuth(tokenA1, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "history msg"}}},
	}))
	require.NoError(t, err)
	time.Sleep(500 * time.Millisecond)
	wsA1.DrainUpdates()
	wsA2.DrainUpdates()

	_, err = env.Message.DeleteHistory(ctx, WithAuth(tokenA1, &apiv1.DeleteHistoryRequest{
		ConversationId: convID, UpToMessageId: sendResp.Msg.MessageId,
	}))
	require.NoError(t, err)

	// Both of A's devices should receive MessageDeletedEvent.
	for _, ws := range []*WSClient{wsA1, wsA2} {
		ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			return sn.GetMessageDeleted() != nil && sn.GetMessageDeleted().ConversationId == convID
		})
	}
}

// ── WebSocket push tests ──

func TestMessage_WS_SendPushAllDevices(t *testing.T) {
	wsA1, wsA2, wsB1, convID, tokenA1, _ := setupThreeDevices(t)
	ctx := context.Background()

	sendResp, err := env.Message.SendMessage(ctx, WithAuth(tokenA1, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "hello from A"}}},
	}))
	require.NoError(t, err)
	msgID := sendResp.Msg.MessageId

	for _, ws := range []*WSClient{wsA1, wsA2, wsB1} {
		sn := ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			return sn.GetMessageEnvelope() != nil && sn.GetMessageEnvelope().MessageId == msgID
		})
		assert.Equal(t, "hello from A", sn.GetMessageEnvelope().Body.GetText().Text)
	}
}

func TestMessage_WS_RecipientMultiDevice(t *testing.T) {
	wsA1, wsA2, _, convID, _, tokenB1 := setupThreeDevices(t)
	ctx := context.Background()

	sendResp, err := env.Message.SendMessage(ctx, WithAuth(tokenB1, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "hello from B"}}},
	}))
	require.NoError(t, err)
	msgID := sendResp.Msg.MessageId

	for _, ws := range []*WSClient{wsA1, wsA2} {
		sn := ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			return sn.GetMessageEnvelope() != nil && sn.GetMessageEnvelope().MessageId == msgID
		})
		assert.Equal(t, "hello from B", sn.GetMessageEnvelope().Body.GetText().Text)
	}
}

func TestMessage_WS_EditAndRecallPush(t *testing.T) {
	wsA1, wsA2, wsB1, convID, tokenA1, _ := setupThreeDevices(t)
	ctx := context.Background()

	sendResp, err := env.Message.SendMessage(ctx, WithAuth(tokenA1, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "to edit"}}},
	}))
	require.NoError(t, err)
	msgID := sendResp.Msg.MessageId

	for _, ws := range []*WSClient{wsA1, wsA2, wsB1} {
		ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			return sn.GetMessageEnvelope() != nil && sn.GetMessageEnvelope().MessageId == msgID
		})
	}

	_, err = env.Message.EditMessage(ctx, WithAuth(tokenA1, &apiv1.EditMessageRequest{
		ConversationId: convID, MessageId: msgID,
		NewBody: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "edited"}}},
	}))
	require.NoError(t, err)

	for _, ws := range []*WSClient{wsA1, wsA2, wsB1} {
		sn := ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			e := sn.GetMessageEnvelope()
			return e != nil && e.MessageId == msgID && e.UpdatedAt != nil
		})
		assert.Equal(t, "edited", sn.GetMessageEnvelope().Body.GetText().Text)
	}

	_, err = env.Message.RecallMessage(ctx, WithAuth(tokenA1, &apiv1.RecallMessageRequest{ConversationId: convID, MessageId: msgID}))
	require.NoError(t, err)

	for _, ws := range []*WSClient{wsA1, wsA2, wsB1} {
		ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			e := sn.GetMessageEnvelope()
			return e != nil && e.MessageId == msgID && e.Body.Type == sharedv1.MessageType_MESSAGE_TYPE_RECALLED
		})
	}
}

func TestMessage_WS_DeletePush(t *testing.T) {
	wsA1, wsA2, wsB1, convID, tokenA1, _ := setupThreeDevices(t)
	ctx := context.Background()

	sendResp, err := env.Message.SendMessage(ctx, WithAuth(tokenA1, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "to delete"}}},
	}))
	require.NoError(t, err)
	msgID := sendResp.Msg.MessageId

	time.Sleep(500 * time.Millisecond)
	wsA1.DrainUpdates()
	wsA2.DrainUpdates()
	wsB1.DrainUpdates()

	_, err = env.Message.DeleteMessages(ctx, WithAuth(tokenA1, &apiv1.DeleteMessagesRequest{ConversationId: convID, MessageIds: []int64{msgID}}))
	require.NoError(t, err)

	for _, ws := range []*WSClient{wsA1, wsA2} {
		sn := ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			return sn.GetMessageDeleted() != nil && sn.GetMessageDeleted().ConversationId == convID
		})
		assert.Contains(t, sn.GetMessageDeleted().MessageIds, msgID)
	}

	time.Sleep(1 * time.Second)
	for _, u := range wsB1.DrainUpdates() {
		assert.Nil(t, u.GetSnUpdate().GetMessageDeleted(), "peer should not receive local message delete")
	}
}

func TestMessage_WS_SNOrdering(t *testing.T) {
	wsA1, _, _, convID, _, tokenB1 := setupThreeDevices(t)
	ctx := context.Background()

	for i := range 5 {
		_, err := env.Message.SendMessage(ctx, WithAuth(tokenB1, &apiv1.SendMessageRequest{
			ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
			Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "seq " + string(rune('A'+i))}}},
		}))
		require.NoError(t, err)
	}

	var sns []int32
	for range 5 {
		sn := wsA1.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			return sn.GetMessageEnvelope() != nil && sn.GetMessageEnvelope().ConversationId == convID
		})
		sns = append(sns, sn.Sn)
	}

	for i := 1; i < len(sns); i++ {
		assert.Greater(t, sns[i], sns[i-1], "sn should be monotonically increasing")
	}
}

// A full page of personal deletions must not truncate either cursor direction.
func TestMessage_VisiblePagination(t *testing.T) {
	ctx := context.Background()
	a, ta := env.RegisterUser(t)
	b, tb := env.RegisterUser(t)
	conv := env.MakeFriends(t, ta, tb, a, b)
	var ids []int64
	for i := range 8 {
		res, err := env.Message.SendMessage(ctx, WithAuth(ta, &apiv1.SendMessageRequest{
			ConversationId: conv, ClientMessageId: int64(i + 1),
			Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "visibility"}}},
		}))
		require.NoError(t, err)
		ids = append(ids, res.Msg.MessageId)
	}
	get := func(token string, id int64) error {
		_, err := env.Message.GetMessage(ctx, WithAuth(token, &apiv1.GetMessageRequest{ConversationId: conv, MessageId: id}))
		return err
	}
	require.Eventually(t, func() bool { return get(ta, ids[7]) == nil }, 5*time.Second, 50*time.Millisecond)
	_, err := env.Message.DeleteMessages(ctx, WithAuth(ta, &apiv1.DeleteMessagesRequest{ConversationId: conv, MessageIds: ids[3:7]}))
	require.NoError(t, err)
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(get(ta, ids[4])))
	require.NoError(t, get(tb, ids[4]))
	page := func(before, after *int64, more bool, want ...int64) {
		t.Helper()
		res, err := env.Message.GetMessageHistory(ctx, WithAuth(ta, &apiv1.GetMessageHistoryRequest{ConversationId: conv, BeforeMessageId: before, AfterMessageId: after, Limit: 2}))
		require.NoError(t, err)
		var got []int64
		for _, msg := range res.Msg.Messages {
			got = append(got, msg.MessageId)
		}
		require.Equal(t, want, got)
		require.Equal(t, more, res.Msg.HasMore)
	}
	page(nil, nil, true, ids[7], ids[2])
	page(nil, &ids[0], true, ids[1], ids[2])
	page(nil, &ids[2], false, ids[7])
	_, err = env.Message.DeleteHistory(ctx, WithAuth(ta, &apiv1.DeleteHistoryRequest{ConversationId: conv, UpToMessageId: ids[1]}))
	require.NoError(t, err)
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(get(ta, ids[1])))
	require.NoError(t, get(tb, ids[1]))
	page(&ids[7], nil, false, ids[2])
	page(nil, nil, false, ids[7], ids[2])
}

func TestMessageContentPolicy(t *testing.T) {
	ctx := context.Background()
	agent := setupTestAgent(t)
	reserved := []*sharedv1.MessageBody{
		{Type: sharedv1.MessageType_MESSAGE_TYPE_GROUP, Content: &sharedv1.MessageBody_Group{Group: &sharedv1.GroupContent{GroupId: 1}}},
		{Type: sharedv1.MessageType_MESSAGE_TYPE_RECALLED, Content: &sharedv1.MessageBody_Recalled{Recalled: &sharedv1.RecalledContent{}}},
		{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Recalled{Recalled: &sharedv1.RecalledContent{}}},
	}
	send := &apiv1.SendMessageRequest{ConversationId: agent.convID, ClientMessageId: 1}
	for _, body := range reserved {
		send.Body = body
		_, err := env.Message.SendMessage(ctx, withAgentAuth(agent.token, send))
		require.True(t, kxerr.Is(err, kxerr.ErrInvalidMessageType))
		_, err = env.Message.SendMessage(ctx, WithAuth(agent.userToken, send))
		require.True(t, kxerr.Is(err, kxerr.ErrInvalidMessageType))
	}
	send.Body = &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_STREAM, Content: &sharedv1.MessageBody_Stream{Stream: &sharedv1.StreamContent{Phase: sharedv1.StreamPhase_STREAM_PHASE_START}}}
	_, err := env.Message.SendMessage(ctx, WithAuth(agent.userToken, send))
	require.True(t, kxerr.Is(err, kxerr.ErrInvalidMessageType))
	send.Body = &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "ordinary message"}}}
	result, err := env.Message.SendMessage(ctx, withAgentAuth(agent.token, send))
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		_, err := env.Message.EditMessage(ctx, withAgentAuth(agent.token, &apiv1.EditMessageRequest{
			ConversationId: agent.convID, MessageId: result.Msg.MessageId, NewBody: reserved[2],
		}))
		return kxerr.Is(err, kxerr.ErrInvalidMessageType)
	}, 4*time.Second, 50*time.Millisecond)
}
