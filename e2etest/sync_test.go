//go:build e2e

package e2etest

import (
	"context"
	"math/rand/v2"
	"testing"
	"time"

	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── RPC tests ──

func TestSync_GetCurrentState(t *testing.T) {
	ctx := context.Background()
	_, token := env.RegisterUser(t)

	resp, err := env.Sync.GetCurrentState(ctx, WithAuth(token, &apiv1.GetCurrentStateRequest{}))
	require.NoError(t, err)
	assert.NotNil(t, resp.Msg.State)
}

func TestSync_GetDifference(t *testing.T) {
	ctx := context.Background()
	_, token := env.RegisterUser(t)

	resp, err := env.Sync.GetDifference(ctx, WithAuth(token, &apiv1.GetDifferenceRequest{Sn: 0}))
	require.NoError(t, err)
	_ = resp
}

// ── WebSocket push tests ──

func TestSync_WS_ReconnectState(t *testing.T) {
	phoneA := RandomPhone()
	phoneB := RandomPhone()

	userIDA, tokenA1 := env.RegisterUserWithDevice(t, phoneA, "a-dev1")
	userIDB, tokenB1 := env.RegisterUserWithDevice(t, phoneB, "b-dev1")
	convID := env.MakeFriends(t, tokenA1, tokenB1, userIDA, userIDB)

	ctx := context.Background()
	stateResp, err := env.Sync.GetCurrentState(ctx, WithAuth(tokenB1, &apiv1.GetCurrentStateRequest{}))
	require.NoError(t, err)
	initialSN := stateResp.Msg.State.LatestSn

	// B is offline. A sends 3 messages.
	sent := make(map[int64]string, 3)
	for i := range 3 {
		text := "offline " + string(rune('1'+i))
		result, err := env.Message.SendMessage(ctx, WithAuth(tokenA1, &apiv1.SendMessageRequest{
			ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
			Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
				Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: text}}},
		}))
		require.NoError(t, err)
		require.NotContains(t, sent, result.Msg.MessageId)
		sent[result.Msg.MessageId] = text
	}

	// Delivery is asynchronous. Follow the actual cursor and match each
	// accepted ID once, even when other updates arrive during the pull.
	pullCtx, cancel := context.WithTimeout(t.Context(), wsTimeout)
	defer cancel()
	cursor := initialSN
	received := make(map[int64]string, len(sent))
	for {
		diff, err := env.Sync.GetDifference(pullCtx, WithAuth(tokenB1, &apiv1.GetDifferenceRequest{Sn: cursor}))
		require.NoError(t, err)
		require.False(t, diff.Msg.UpdateTooLong)
		for _, u := range diff.Msg.Updates {
			require.Greater(t, u.Sn, cursor)
			cursor = u.Sn
			m := u.GetMessageEnvelope()
			// Accepting the contact sends a separate greeting from B to A.
			if m.GetConversationId() != convID || m.GetSenderId() == userIDB {
				continue
			}
			require.Contains(t, sent, m.MessageId)
			require.NotContains(t, received, m.MessageId)
			require.Equal(t, userIDA, m.SenderId)
			received[m.MessageId] = m.GetBody().GetText().GetText()
		}
		require.Equal(t, cursor, diff.Msg.Sn)
		if diff.Msg.HasMore {
			require.NotEmpty(t, diff.Msg.Updates)
			continue
		}
		if len(received) == len(sent) {
			break
		}
		select {
		case <-pullCtx.Done():
			t.Fatalf("received %d of %d offline messages", len(received), len(sent))
		case <-time.After(50 * time.Millisecond):
		}
	}
	require.Equal(t, sent, received)

	// B reconnects WS and receives new messages in real time.
	wsB := ConnectWS(t, env.GatewayWSURL, tokenB1, "b-dev1")
	time.Sleep(200 * time.Millisecond)
	wsB.DrainUpdates()

	sendResp, err := env.Message.SendMessage(ctx, WithAuth(tokenA1, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "after reconnect"}}},
	}))
	require.NoError(t, err)

	sn := wsB.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
		m := sn.GetMessageEnvelope()
		return m.GetConversationId() == convID && m.GetMessageId() == sendResp.Msg.MessageId && m.GetSenderId() == userIDA
	})
	assert.Equal(t, "after reconnect", sn.GetMessageEnvelope().Body.GetText().Text)
}
