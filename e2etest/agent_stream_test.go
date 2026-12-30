//go:build e2e

package e2etest

import (
	"context"
	"math/rand/v2"
	"testing"
	"time"

	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-x/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAgent_StreamLifecycle exercises the complete streaming message flow:
//
//  1. Agent creates a stream message (SendMessage with STREAM)
//  2. Agent pushes 3 deltas (PushStreamDelta)
//  3. Agent finalizes the stream (EndStream with accumulated_text)
//  4. User receives stream updates via WS (START, DELTA, END phases)
//  5. Verify final content via GetMessage (phase=END, accumulated_text)
//  6. Verify final content via GetMessageHistory
func TestAgent_StreamLifecycle(t *testing.T) {
	ctx := context.Background()
	agent := setupTestAgent(t)
	agentClient := env.Message

	time.Sleep(500 * time.Millisecond)
	agent.ws.DrainUpdates()

	// ── Step 1: Agent creates a stream message ──
	clientID := rand.Int64N(999999999) + 1 //nolint:gosec
	streamResp, err := agentClient.SendMessage(ctx, withAgentAuth(agent.token, &apiv1.SendMessageRequest{
		ConversationId:  agent.convID,
		ClientMessageId: clientID,
		Body: &sharedv1.MessageBody{
			Type: sharedv1.MessageType_MESSAGE_TYPE_STREAM,
			Content: &sharedv1.MessageBody_Stream{Stream: &sharedv1.StreamContent{
				Phase: sharedv1.StreamPhase_STREAM_PHASE_START,
			}},
		},
	}))
	require.NoError(t, err)
	streamMsgID := streamResp.Msg.MessageId
	require.Positive(t, streamMsgID)
	t.Logf("agent created stream, msg_id=%d", streamMsgID)

	// ── Step 2: Agent pushes 3 deltas ──
	deltas := []string{"Hello ", "streaming ", "world!"}
	for i, d := range deltas {
		time.Sleep(100 * time.Millisecond)
		_, err := agentClient.PushStreamDelta(ctx, withAgentAuth(agent.token, &apiv1.PushStreamDeltaRequest{
			ConversationId: agent.convID,
			MessageId:      streamMsgID,
			Seq:            int32(i + 1),
			Delta:          d,
		}))
		require.NoError(t, err, "push delta seq=%d", i+1)
		t.Logf("pushed delta seq=%d: %q", i+1, d)
	}

	// ── Step 3: Agent finalizes the stream ──
	time.Sleep(200 * time.Millisecond)
	_, err = agentClient.EndStream(ctx, withAgentAuth(agent.token, &apiv1.EndStreamRequest{
		ConversationId:  agent.convID,
		MessageId:       streamMsgID,
		AccumulatedText: "Hello streaming world!",
	}))
	require.NoError(t, err)
	t.Log("agent finalized stream")

	// ── Step 4: Collect stream updates from WS ──
	var receivedDeltas []string
	var gotEnd bool

	for !gotEnd {
		u := agent.ws.WaitForUpdate(15*time.Second, func(u *apiv1.Update) bool {
			if sn := u.GetSnUpdate(); sn != nil {
				e := sn.GetMessageEnvelope()
				if e != nil && e.MessageId == streamMsgID {
					return true
				}
			}
			if nsn := u.GetNonSnUpdate(); nsn != nil {
				e := nsn.GetMessageEnvelope()
				if e != nil && e.MessageId == streamMsgID {
					return true
				}
			}
			return false
		})

		var sc *sharedv1.StreamContent
		if nsn := u.GetNonSnUpdate(); nsn != nil {
			if e := nsn.GetMessageEnvelope(); e != nil {
				sc = e.Body.GetStream()
			}
		}
		if sc == nil {
			if sn := u.GetSnUpdate(); sn != nil {
				if e := sn.GetMessageEnvelope(); e != nil {
					sc = e.Body.GetStream()
				}
			}
		}
		if sc == nil {
			continue
		}

		switch sc.Phase {
		case sharedv1.StreamPhase_STREAM_PHASE_START:
			t.Log("received START")
		case sharedv1.StreamPhase_STREAM_PHASE_DELTA:
			receivedDeltas = append(receivedDeltas, sc.Delta)
			t.Logf("received DELTA seq=%d: %q", sc.Seq, sc.Delta)
		case sharedv1.StreamPhase_STREAM_PHASE_END:
			assert.Equal(t, "Hello streaming world!", sc.AccumulatedText)
			t.Logf("received END: %q", sc.AccumulatedText)
			gotEnd = true
		default:
			t.Fatalf("unexpected stream phase: %v", sc.Phase)
		}
	}

	assert.GreaterOrEqual(t, len(receivedDeltas), 1, "expected at least 1 delta")
	t.Logf("total deltas received: %d", len(receivedDeltas))

	// ── Step 5: Verify via GetMessage ──
	getMsgResp, err := env.Message.GetMessage(ctx, WithAuth(agent.userToken, &apiv1.GetMessageRequest{
		ConversationId: agent.convID,
		MessageId:      streamMsgID,
	}))
	require.NoError(t, err)
	assert.Equal(t, clientID, getMsgResp.Msg.Message.GetClientMessageId())
	finalMsg := getMsgResp.Msg.Message
	require.NotNil(t, finalMsg)
	assert.Equal(t, sharedv1.MessageType_MESSAGE_TYPE_STREAM, finalMsg.Body.Type)
	finalStream := finalMsg.Body.GetStream()
	require.NotNil(t, finalStream)
	assert.Equal(t, sharedv1.StreamPhase_STREAM_PHASE_END, finalStream.Phase)
	assert.Equal(t, "Hello streaming world!", finalStream.AccumulatedText)
	t.Log("GetMessage verified stream END")

	// ── Step 6: Verify via GetMessageHistory ──
	histResp, err := env.Message.GetMessageHistory(ctx, WithAuth(agent.userToken, &apiv1.GetMessageHistoryRequest{
		ConversationId: agent.convID,
		Limit:          10,
	}))
	require.NoError(t, err)
	var found bool
	for _, m := range histResp.Msg.Messages {
		if m.MessageId == streamMsgID {
			s := m.Body.GetStream()
			require.NotNil(t, s)
			assert.Equal(t, sharedv1.StreamPhase_STREAM_PHASE_END, s.Phase)
			assert.Equal(t, "Hello streaming world!", s.AccumulatedText)
			found = true
			break
		}
	}
	assert.True(t, found, "stream message not found in history")
	t.Log("GetMessageHistory verified stream END")

	// Exercise the SDK builder as well as the direct RPC request above.
	writer, err := client.New(agent.token, env.ServerAddr).StartStream(ctx, agent.convID)
	require.NoError(t, err)
	const sdkText = "SDK streaming check"
	require.NoError(t, writer.Push(ctx, sdkText))
	require.NoError(t, writer.End(ctx, sdkText))
	// EndStream acknowledges publication. Wait for the committed sync event
	// before reading history, including on the independent message backend.
	completed := agent.ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
		msg := sn.GetMessageEnvelope()
		stream := msg.GetBody().GetStream()
		return msg.GetSenderId() == agent.agentUserID && msg.GetConversationId() == agent.convID &&
			msg.GetMessageId() != streamMsgID && stream.GetPhase() == sharedv1.StreamPhase_STREAM_PHASE_END && stream.GetAccumulatedText() == sdkText
	})
	sdkID := completed.GetMessageEnvelope().GetMessageId()
	require.Positive(t, sdkID)
	history, err := env.Message.GetMessageHistory(ctx, WithAuth(agent.userToken, &apiv1.GetMessageHistoryRequest{ConversationId: agent.convID, Limit: 10}))
	require.NoError(t, err)
	for _, message := range history.Msg.Messages {
		stream := message.GetBody().GetStream()
		if message.GetMessageId() == sdkID && stream.GetPhase() == sharedv1.StreamPhase_STREAM_PHASE_END && stream.GetAccumulatedText() == sdkText {
			return
		}
	}
	t.Fatal("SDK stream was not finalized")
}

// TestAgent_StreamError exercises the error termination path:
//
//  1. Agent creates a stream
//  2. Agent pushes 1 delta
//  3. Agent terminates with ErrorStream
//  4. User receives ERROR phase via WS
//  5. Verify error state via GetMessage
func TestAgent_StreamError(t *testing.T) {
	ctx := context.Background()
	agent := setupTestAgent(t)
	agentClient := env.Message

	time.Sleep(500 * time.Millisecond)
	agent.ws.DrainUpdates()

	// Create stream.
	clientID := rand.Int64N(999999999) + 1 //nolint:gosec
	streamResp, err := agentClient.SendMessage(ctx, withAgentAuth(agent.token, &apiv1.SendMessageRequest{
		ConversationId:  agent.convID,
		ClientMessageId: clientID,
		Body: &sharedv1.MessageBody{
			Type:    sharedv1.MessageType_MESSAGE_TYPE_STREAM,
			Content: &sharedv1.MessageBody_Stream{Stream: &sharedv1.StreamContent{}},
		},
	}))
	require.NoError(t, err)
	streamMsgID := streamResp.Msg.MessageId
	t.Logf("created stream msg_id=%d", streamMsgID)

	// Push 1 delta.
	time.Sleep(100 * time.Millisecond)
	_, err = agentClient.PushStreamDelta(ctx, withAgentAuth(agent.token, &apiv1.PushStreamDeltaRequest{
		ConversationId: agent.convID,
		MessageId:      streamMsgID,
		Seq:            1,
		Delta:          "partial content",
	}))
	require.NoError(t, err)

	// Terminate with error.
	time.Sleep(100 * time.Millisecond)
	_, err = agentClient.ErrorStream(ctx, withAgentAuth(agent.token, &apiv1.ErrorStreamRequest{
		ConversationId: agent.convID,
		MessageId:      streamMsgID,
		ErrorMessage:   "generation failed: rate limit exceeded",
	}))
	require.NoError(t, err)
	t.Log("agent sent ErrorStream")

	// Wait for ERROR phase via WS.
	var gotError bool
	for !gotError {
		u := agent.ws.WaitForUpdate(15*time.Second, func(u *apiv1.Update) bool {
			if sn := u.GetSnUpdate(); sn != nil {
				e := sn.GetMessageEnvelope()
				if e != nil && e.MessageId == streamMsgID {
					return true
				}
			}
			if nsn := u.GetNonSnUpdate(); nsn != nil {
				e := nsn.GetMessageEnvelope()
				if e != nil && e.MessageId == streamMsgID {
					return true
				}
			}
			return false
		})

		var sc *sharedv1.StreamContent
		if nsn := u.GetNonSnUpdate(); nsn != nil {
			if e := nsn.GetMessageEnvelope(); e != nil {
				sc = e.Body.GetStream()
			}
		}
		if sc == nil {
			if sn := u.GetSnUpdate(); sn != nil {
				if e := sn.GetMessageEnvelope(); e != nil {
					sc = e.Body.GetStream()
				}
			}
		}
		if sc == nil {
			continue
		}

		if sc.Phase == sharedv1.StreamPhase_STREAM_PHASE_ERROR {
			assert.Equal(t, "generation failed: rate limit exceeded", sc.ErrorMessage)
			t.Logf("received ERROR: %q", sc.ErrorMessage)
			gotError = true
		}
	}

	// Verify via GetMessage.
	getMsgResp, err := env.Message.GetMessage(ctx, WithAuth(agent.userToken, &apiv1.GetMessageRequest{
		ConversationId: agent.convID,
		MessageId:      streamMsgID,
	}))
	require.NoError(t, err)
	assert.Equal(t, clientID, getMsgResp.Msg.Message.GetClientMessageId())
	errStream := getMsgResp.Msg.Message.Body.GetStream()
	require.NotNil(t, errStream)
	assert.Equal(t, sharedv1.StreamPhase_STREAM_PHASE_ERROR, errStream.Phase)
	assert.Equal(t, "generation failed: rate limit exceeded", errStream.ErrorMessage)
	t.Log("GetMessage verified ERROR state")

	// Verify pushing more deltas after error is rejected.
	_, err = agentClient.PushStreamDelta(ctx, withAgentAuth(agent.token, &apiv1.PushStreamDeltaRequest{
		ConversationId: agent.convID,
		MessageId:      streamMsgID,
		Seq:            2,
		Delta:          "should fail",
	}))
	require.Error(t, err, "push after error should fail")
	t.Logf("push after error correctly rejected: %v", err)

	// Verify EndStream after error is also rejected.
	_, err = agentClient.EndStream(ctx, withAgentAuth(agent.token, &apiv1.EndStreamRequest{
		ConversationId:  agent.convID,
		MessageId:       streamMsgID,
		AccumulatedText: "should fail",
	}))
	require.Error(t, err, "EndStream after error should fail")
	t.Logf("EndStream after error correctly rejected: %v", err)
}
