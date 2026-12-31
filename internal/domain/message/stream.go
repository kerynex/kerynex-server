package message

import (
	"context"
	"fmt"
	"github.com/kerynex/kerynex-x/kxlog"
	"time"

	kxerr "github.com/kerynex/kerynex-proto/errors"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/infra"
	natsv1 "github.com/kerynex/kerynex-server/pkg/proto/interservice/nats/v1"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

const (
	streamBufPrefix  = "stream_buf:"
	streamSeqPrefix  = "stream_seq:"
	streamDonePrefix = "stream_done:" // set after END or ERROR to reject late writes
	streamBufTTL     = 30 * time.Minute
	streamDoneTTL    = 10 * time.Minute
	streamMaxSize    = 64 * 1024 // 64KB
)

// StreamService handles streaming message lifecycle.
type StreamService struct {
	rdb  redis.UniversalClient
	pub  *infra.Publisher
	repo *Repository
}

// NewStreamService creates a new stream service.
func NewStreamService(rdb redis.UniversalClient, pub *infra.Publisher, repo *Repository) *StreamService {
	return &StreamService{rdb: rdb, pub: pub, repo: repo}
}

// activeStream binds every stream mutation to its original author and message.
// The START event is persisted asynchronously, so allow a short propagation delay.
func (s *StreamService) activeStream(ctx context.Context, agent int32, conv, id int64) (*sharedv1.MessageEnvelope, error) {
	if err := s.repo.checkSending(ctx, agent); err != nil {
		return nil, err
	}
	allowed, err := s.repo.CanSend(ctx, conv, agent)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, kxerr.ErrNotConversationMember
	}
	for attempt := 0; ; attempt++ {
		start, err := s.repo.GetMessage(ctx, conv, id)
		if err != nil {
			return nil, err
		}
		if start != nil {
			if start.SenderId != agent {
				return nil, kxerr.ErrNotMessageSender
			}
			stream := start.GetBody().GetStream()
			if stream == nil {
				return nil, kxerr.ErrStreamNotFound
			}
			if stream.Phase != sharedv1.StreamPhase_STREAM_PHASE_START {
				return nil, kxerr.ErrStreamAlreadyEnded
			}
			return start, nil
		}
		if attempt >= 6 {
			return nil, kxerr.ErrStreamNotFound
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After((10 * time.Millisecond) << attempt):
		}
	}
}

// PushDelta appends a delta to the Redis buffer and publishes
// NonSnUpdate to all online members.
func (s *StreamService) PushDelta(ctx context.Context, agentUserID int32, conversationID, messageID int64, seq int32, delta string) error {
	start, err := s.activeStream(ctx, agentUserID, conversationID, messageID)
	if err != nil {
		return err
	}
	// Reject writes to a terminated stream.
	doneKey := fmt.Sprintf("%s%d:%d", streamDonePrefix, conversationID, messageID)
	if exists, _ := s.rdb.Exists(ctx, doneKey).Result(); exists > 0 {
		return kxerr.ErrStreamAlreadyEnded
	}

	// Seq dedup: reject duplicate or out-of-order deltas.
	seqKey := fmt.Sprintf("%s%d:%d", streamSeqPrefix, conversationID, messageID)
	lastSeq, _ := s.rdb.Get(ctx, seqKey).Int()
	if int(seq) <= lastSeq {
		return nil // duplicate, silently ignore
	}
	if lastSeq > 0 && int(seq) > lastSeq+1 {
		kxlog.Warn("stream seq gap detected",
			zap.Int64("conversation_id", conversationID),
			zap.Int64("message_id", messageID),
			zap.Int("expected", lastSeq+1),
			zap.Int32("got", seq))
	}
	s.rdb.Set(ctx, seqKey, int(seq), streamBufTTL)

	// Append to Redis buffer.
	key := fmt.Sprintf("%s%d:%d", streamBufPrefix, conversationID, messageID)
	newLen, err := s.rdb.Append(ctx, key, delta).Result()
	if err != nil {
		return fmt.Errorf("append stream delta: %w", err)
	}
	s.rdb.Expire(ctx, key, streamBufTTL)

	// Auto-end if buffer exceeds max size.
	if newLen > streamMaxSize {
		accumulated, _ := s.rdb.Get(ctx, key).Result()
		return s.endStream(ctx, agentUserID, conversationID, messageID, accumulated, nil)
	}

	// Build NonSnUpdate with StreamContent(DELTA).
	env := &sharedv1.MessageEnvelope{
		MessageId:       messageID,
		ConversationId:  conversationID,
		SenderId:        agentUserID,
		CreatedAt:       start.CreatedAt,
		UpdatedAt:       proto.Int64(time.Now().UnixMilli()),
		ClientMessageId: start.ClientMessageId,
		ReplyTo:         start.ReplyTo,
		ThreadRootId:    start.ThreadRootId,
		Metadata:        start.Metadata,
		Body: &sharedv1.MessageBody{
			Type: sharedv1.MessageType_MESSAGE_TYPE_STREAM,
			Content: &sharedv1.MessageBody_Stream{
				Stream: &sharedv1.StreamContent{
					Phase: sharedv1.StreamPhase_STREAM_PHASE_DELTA,
					Seq:   seq,
					Delta: delta,
				},
			},
		},
	}

	// Query online members and publish directly to push.online.{device_id}.
	// Server does this directly, not through Sync.
	memberIDs, err := s.repo.ListConversationMemberIDs(ctx, conversationID)
	if err != nil {
		return fmt.Errorf("list members for delta: %w", err)
	}

	nonSnUpdate := &sharedv1.NonSnUpdate{
		Update: &sharedv1.NonSnUpdate_MessageEnvelope{MessageEnvelope: env},
	}
	for _, uid := range memberIDs {
		devices, err := s.repo.ListOnlineDevices(ctx, uid)
		if err != nil {
			continue
		}
		for _, deviceID := range devices {
			event := &natsv1.OnlinePushEvent{
				DeviceId: deviceID,
				UserId:   uid,
				Payload:  &natsv1.OnlinePushEvent_NonSnUpdate{NonSnUpdate: nonSnUpdate},
			}
			if err := s.pub.PublishOnlinePush(ctx, uid, deviceID, event); err != nil {
				kxlog.Warn("publish stream delta", zap.String("device_id", deviceID), zap.Error(err))
			}
		}
	}
	return nil
}

// EndStream finalizes the stream with accumulated content.
func (s *StreamService) EndStream(ctx context.Context, agentUserID int32, conversationID, messageID int64, accumulatedText string, entities []*sharedv1.MessageEntity) error {
	return s.endStream(ctx, agentUserID, conversationID, messageID, accumulatedText, entities)
}

// ErrorStream terminates the stream with an error.
func (s *StreamService) ErrorStream(ctx context.Context, agentUserID int32, conversationID, messageID int64, errorMessage string) error {
	start, err := s.activeStream(ctx, agentUserID, conversationID, messageID)
	if err != nil {
		return err
	}
	// Atomically claim termination — only one caller wins.
	doneKey := fmt.Sprintf("%s%d:%d", streamDonePrefix, conversationID, messageID)
	claimed, err := s.rdb.SetNX(ctx, doneKey, 1, streamDoneTTL).Result()
	if err != nil {
		return fmt.Errorf("set stream done key: %w", err)
	}
	if !claimed {
		return kxerr.ErrStreamAlreadyEnded
	}

	// Read partial content from Redis.
	key := fmt.Sprintf("%s%d:%d", streamBufPrefix, conversationID, messageID)
	seqKey := fmt.Sprintf("%s%d:%d", streamSeqPrefix, conversationID, messageID)
	partial, _ := s.rdb.Get(ctx, key).Result()
	s.rdb.Del(ctx, key, seqKey)

	env := &sharedv1.MessageEnvelope{
		MessageId:       messageID,
		ConversationId:  conversationID,
		SenderId:        agentUserID,
		CreatedAt:       start.CreatedAt,
		UpdatedAt:       proto.Int64(time.Now().UnixMilli()),
		ClientMessageId: start.ClientMessageId,
		ReplyTo:         start.ReplyTo,
		ThreadRootId:    start.ThreadRootId,
		Metadata:        start.Metadata,
		Body: &sharedv1.MessageBody{
			Type: sharedv1.MessageType_MESSAGE_TYPE_STREAM,
			Content: &sharedv1.MessageBody_Stream{
				Stream: &sharedv1.StreamContent{
					Phase:           sharedv1.StreamPhase_STREAM_PHASE_ERROR,
					AccumulatedText: partial,
					ErrorMessage:    errorMessage,
				},
			},
		},
	}

	event := &natsv1.MessageEvent{ConversationId: conversationID, Envelope: env}
	return s.pub.PublishMessage(ctx, conversationID, event)
}

func (s *StreamService) endStream(ctx context.Context, agentUserID int32, conversationID, messageID int64, accumulatedText string, entities []*sharedv1.MessageEntity) error {
	start, err := s.activeStream(ctx, agentUserID, conversationID, messageID)
	if err != nil {
		return err
	}
	// Atomically claim termination — only one caller wins.
	doneKey := fmt.Sprintf("%s%d:%d", streamDonePrefix, conversationID, messageID)
	claimed, err := s.rdb.SetNX(ctx, doneKey, 1, streamDoneTTL).Result()
	if err != nil {
		return fmt.Errorf("set stream done key: %w", err)
	}
	if !claimed {
		return kxerr.ErrStreamAlreadyEnded
	}

	// Clean up Redis buffer and seq tracker.
	key := fmt.Sprintf("%s%d:%d", streamBufPrefix, conversationID, messageID)
	seqKey := fmt.Sprintf("%s%d:%d", streamSeqPrefix, conversationID, messageID)
	s.rdb.Del(ctx, key, seqKey)

	env := &sharedv1.MessageEnvelope{
		MessageId:       messageID,
		ConversationId:  conversationID,
		SenderId:        agentUserID,
		CreatedAt:       start.CreatedAt,
		UpdatedAt:       proto.Int64(time.Now().UnixMilli()),
		ClientMessageId: start.ClientMessageId,
		ReplyTo:         start.ReplyTo,
		ThreadRootId:    start.ThreadRootId,
		Metadata:        start.Metadata,
		Body: &sharedv1.MessageBody{
			Type: sharedv1.MessageType_MESSAGE_TYPE_STREAM,
			Content: &sharedv1.MessageBody_Stream{
				Stream: &sharedv1.StreamContent{
					Phase:           sharedv1.StreamPhase_STREAM_PHASE_END,
					AccumulatedText: accumulatedText,
					Entities:        entities,
				},
			},
		},
	}

	event := &natsv1.MessageEvent{ConversationId: conversationID, Envelope: env}
	return s.pub.PublishMessage(ctx, conversationID, event)
}
