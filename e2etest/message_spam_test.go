//go:build e2e

package e2etest

import (
	"context"
	"fmt"
	"math/rand/v2"
	"sort"
	"sync"
	"testing"
	"time"

	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const spamCount = 50 // messages per user

// TestMessage_WS_FriendSpam verifies correctness under concurrent
// bidirectional messaging between two friends (A sends 50, B sends 50
// simultaneously). Checks message completeness, SN ordering,
// persistence, conversation metadata, sync pull, and multi-device
// consistency.
func TestMessage_WS_FriendSpam(t *testing.T) {
	wsA1, wsA2, wsB1, convID, tokenA1, tokenB1 := setupThreeDevices(t)
	ctx := context.Background()

	// ── Phase 1: concurrent send ──

	type sentMsg struct {
		senderID int32
		msgID    int64
		text     string
	}

	var (
		mu       sync.Mutex
		allSent  []sentMsg
		sendErrs []error
	)

	var wg sync.WaitGroup
	send := func(token string, senderID int32, prefix string) {
		defer wg.Done()
		for i := range spamCount {
			text := fmt.Sprintf("%s-%03d", prefix, i)
			resp, err := env.Message.SendMessage(ctx, WithAuth(token, &apiv1.SendMessageRequest{
				ConversationId:  convID,
				ClientMessageId: rand.Int64N(999999999999) + 1, //nolint:gosec
				Body: &sharedv1.MessageBody{
					Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
					Content: &sharedv1.MessageBody_Text{
						Text: &sharedv1.TextContent{Text: text},
					},
				},
			}))
			mu.Lock()
			if err != nil {
				sendErrs = append(sendErrs, err)
			} else {
				allSent = append(allSent, sentMsg{
					senderID: senderID,
					msgID:    resp.Msg.MessageId,
					text:     text,
				})
			}
			mu.Unlock()
		}
	}

	wg.Add(2)
	go send(tokenA1, wsA1.userID, "A")
	go send(tokenB1, wsB1.userID, "B")
	wg.Wait()

	require.Empty(t, sendErrs, "send errors: %v", sendErrs)
	require.Len(t, allSent, spamCount*2)

	sentByID := make(map[int64]sentMsg, len(allSent))
	for _, s := range allSent {
		sentByID[s.msgID] = s
	}

	// ── Phase 2: collect WS pushes ──

	collectAll := func(ws *WSClient, label string) []*sharedv1.SnUpdate {
		var got []*sharedv1.SnUpdate
		deadline := time.After(30 * time.Second)
		for len(got) < spamCount*2 {
			remaining := spamCount*2 - len(got)
			_ = remaining
			select {
			case <-deadline:
				t.Fatalf("%s: timeout — received %d/%d messages", label, len(got), spamCount*2)
				return got
			default:
			}
			u := ws.WaitForUpdate(30*time.Second, func(u *apiv1.Update) bool {
				sn := u.GetSnUpdate()
				if sn == nil {
					return false
				}
				env := sn.GetMessageEnvelope()
				return env != nil && env.ConversationId == convID
			})
			got = append(got, u.GetSnUpdate())
		}
		return got
	}

	updatesA1 := collectAll(wsA1, "A1")
	updatesA2 := collectAll(wsA2, "A2")
	updatesB1 := collectAll(wsB1, "B1")

	// ── V1: message completeness ──

	assertComplete := func(updates []*sharedv1.SnUpdate, label string) {
		received := make(map[int64]bool, len(updates))
		for _, u := range updates {
			received[u.GetMessageEnvelope().MessageId] = true
		}
		for _, s := range allSent {
			assert.True(t, received[s.msgID], "%s missing message_id=%d text=%s", label, s.msgID, s.text)
		}
	}
	assertComplete(updatesA1, "A1")
	assertComplete(updatesA2, "A2")
	assertComplete(updatesB1, "B1")

	// ── V2: SN monotonically increasing ──

	assertSNOrdering := func(updates []*sharedv1.SnUpdate, label string) []int32 {
		sns := make([]int32, len(updates))
		for i, u := range updates {
			sns[i] = u.Sn
		}
		sorted := make([]int32, len(sns))
		copy(sorted, sns)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
		for i := 1; i < len(sorted); i++ {
			assert.Greater(t, sorted[i], sorted[i-1], "%s: duplicate sn %d", label, sorted[i])
		}
		return sorted
	}
	snsA := assertSNOrdering(updatesA1, "A1")
	assertSNOrdering(updatesA2, "A2")
	snsB := assertSNOrdering(updatesB1, "B1")

	// ── V3: SN contiguous (no gaps) ──

	assertSNContiguous := func(sns []int32, label string) {
		if len(sns) < 2 {
			return
		}
		for i := 1; i < len(sns); i++ {
			assert.Equal(t, sns[i-1]+1, sns[i], "%s: sn gap between %d and %d", label, sns[i-1], sns[i])
		}
	}
	assertSNContiguous(snsA, "A")
	assertSNContiguous(snsB, "B")

	// ── V7 + V8: content and sender correctness ──

	assertContentAndSender := func(updates []*sharedv1.SnUpdate, label string) {
		for _, u := range updates {
			env := u.GetMessageEnvelope()
			s, ok := sentByID[env.MessageId]
			if !ok {
				t.Errorf("%s: unexpected message_id=%d", label, env.MessageId)
				continue
			}
			assert.Equal(t, s.text, env.Body.GetText().Text, "%s: content mismatch for msg %d", label, env.MessageId)
			assert.Equal(t, s.senderID, env.SenderId, "%s: sender mismatch for msg %d", label, env.MessageId)
		}
	}
	assertContentAndSender(updatesA1, "A1")
	assertContentAndSender(updatesB1, "B1")

	// ── V9: multi-device consistency (A1 == A2) ──

	idsA1 := make(map[int64]bool, len(updatesA1))
	for _, u := range updatesA1 {
		idsA1[u.GetMessageEnvelope().MessageId] = true
	}
	idsA2 := make(map[int64]bool, len(updatesA2))
	for _, u := range updatesA2 {
		idsA2[u.GetMessageEnvelope().MessageId] = true
	}
	assert.Equal(t, idsA1, idsA2, "A1 and A2 should receive identical message sets")

	// ── V4: persistence — all messages in history ──

	time.Sleep(2 * time.Second) // allow Sync to finish persisting

	var allHistory []*sharedv1.MessageEnvelope
	var cursor *int64
	for {
		histResp, err := env.Message.GetMessageHistory(ctx, WithAuth(tokenA1, &apiv1.GetMessageHistoryRequest{
			ConversationId:  convID,
			Limit:           100,
			BeforeMessageId: cursor,
		}))
		require.NoError(t, err)
		if len(histResp.Msg.Messages) == 0 {
			break
		}
		allHistory = append(allHistory, histResp.Msg.Messages...)
		last := histResp.Msg.Messages[len(histResp.Msg.Messages)-1].MessageId
		cursor = &last
	}

	histIDs := make(map[int64]bool, len(allHistory))
	for _, m := range allHistory {
		histIDs[m.MessageId] = true
	}
	for _, s := range allSent {
		assert.True(t, histIDs[s.msgID], "message_id=%d not persisted in history", s.msgID)
	}

	// ── V5: conversation metadata ──

	convResp, err := env.Conversation.GetConversation(ctx, WithAuth(tokenA1, &apiv1.GetConversationRequest{ConversationId: convID}))
	require.NoError(t, err)
	lastMsgID := convResp.Msg.Conversation.LastMessageId

	// The last_message_id should be one of the sent messages.
	_, isKnown := sentByID[lastMsgID]
	assert.True(t, isKnown, "last_message_id=%d is not a sent message", lastMsgID)

	// ── V6: sync pull consistency ──

	var syncMsgCount int
	var syncSN int32
	for {
		diffResp, err := env.Sync.GetDifference(ctx, WithAuth(tokenA1, &apiv1.GetDifferenceRequest{Sn: syncSN}))
		require.NoError(t, err)
		for _, u := range diffResp.Msg.Updates {
			if u.GetMessageEnvelope() != nil && u.GetMessageEnvelope().ConversationId == convID {
				syncMsgCount++
			}
		}
		syncSN = diffResp.Msg.Sn
		if !diffResp.Msg.HasMore {
			break
		}
	}
	assert.GreaterOrEqual(t, syncMsgCount, spamCount*2, "sync pull should contain all %d messages", spamCount*2)
}
