// Package sync implements the Sync process consumers.
// Sync consumes MESSAGES and UPDATES streams, persists data, and
// routes pushes to online/offline/agent channels.
package sync

import (
	"context"
	"fmt"
	"github.com/jackc/pgx/v5"
	"time"

	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/infra"
	"github.com/kerynex/kerynex-server/internal/model"
	"github.com/kerynex/kerynex-server/internal/storage"
	natsv1 "github.com/kerynex/kerynex-server/pkg/proto/interservice/nats/v1"
	"github.com/kerynex/kerynex-x/kxlog"
	"github.com/nats-io/nats.go"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

const (
	msgMaxDeliver = 10
	msgAckWait    = 60 * time.Second
)

// MessageConsumer consumes MessageEvent from the MESSAGES stream,
// persists messages, updates conversation metadata, and publishes
// UpdateEvents for each conversation member.
type MessageConsumer struct {
	messages      storage.Messages
	conversations *ConversationRepo
	pub           *infra.Publisher
	sub           *nats.Subscription
}

// NewMessageConsumer creates a new MESSAGES stream consumer.
func NewMessageConsumer(
	messages storage.Messages,
	conversations *ConversationRepo,
	pub *infra.Publisher,
) *MessageConsumer {
	return &MessageConsumer{
		messages:      messages,
		conversations: conversations,
		pub:           pub,
	}
}

// Start subscribes to the MESSAGES stream with a durable consumer group.
func (c *MessageConsumer) Start(js nats.JetStreamContext) error {
	window, err := deliveryWindow(js, "MESSAGES", "sync-messages")
	if err != nil {
		return err
	}
	sub, err := js.QueueSubscribe(
		"msg.>",
		"sync-messages",
		c.handle,
		nats.Durable("sync-messages"),
		nats.ManualAck(),
		nats.MaxAckPending(window),
		nats.MaxDeliver(msgMaxDeliver),
		nats.AckWait(msgAckWait),
	)
	if err != nil {
		return fmt.Errorf("subscribe msg.>: %w", err)
	}
	c.sub = sub
	return nil
}

// Stop unsubscribes from the MESSAGES stream.
func (c *MessageConsumer) Stop() error {
	if c.sub != nil {
		return c.sub.Drain()
	}
	return nil
}

func (c *MessageConsumer) handle(msg *nats.Msg) {
	ctx := context.Background()

	meta, _ := msg.Metadata()
	var numDelivered uint64
	if meta != nil {
		numDelivered = meta.NumDelivered
	}

	if numDelivered >= msgMaxDeliver {
		kxlog.Error("msg consumer: max delivery reached, discarding",
			zap.Uint64("num_delivered", numDelivered),
		)
		_ = msg.Ack()
		return
	}

	var event natsv1.MessageEvent
	if err := proto.Unmarshal(msg.Data, &event); err != nil {
		kxlog.Error("msg consumer: unmarshal failed", zap.Error(err))
		_ = msg.Ack()
		return
	}

	kxlog.Info("msg consumer: received",
		zap.Int64("conversation_id", event.ConversationId),
		zap.Int64("message_id", event.GetEnvelope().GetMessageId()),
		zap.Uint64("num_delivered", numDelivered),
		infra.ProtoType("event", &event),
	)

	if err := c.processMessage(ctx, &event); err != nil {
		kxlog.Error("process MessageEvent",
			zap.Int64("conversation_id", event.ConversationId),
			zap.Error(err),
		)
		_ = msg.Nak()
		return
	}

	_ = msg.Ack()
}

func (c *MessageConsumer) processMessage(ctx context.Context, event *natsv1.MessageEvent) error {
	env := event.Envelope
	if env == nil {
		return fmt.Errorf("nil envelope")
	}

	if env.SenderId > 0 && env.Body.GetRecalled() == nil {
		var retired bool
		if err := c.conversations.pool.QueryRow(ctx, "SELECT retired FROM users WHERE id=$1", env.SenderId).Scan(&retired); err != nil {
			return err
		}
		if retired {
			storage.Redact(env, time.Now().UnixMilli())
		}
	}
	// 1. Persist message (upsert handles new/edit/recall).
	if err := c.messages.UpsertMessage(ctx, env); err != nil {
		return fmt.Errorf("upsert message: %w", err)
	}

	isNew := env.UpdatedAt == nil && env.Body.Type != sharedv1.MessageType_MESSAGE_TYPE_RECALLED

	if isNew {
		// 2. Update conversation metadata only for new messages.
		convType := model.ConversationType(env.ConversationId)
		if err := c.conversations.UpsertConversation(ctx, env.ConversationId, int16(convType), env.MessageId, env.CreatedAt); err != nil { //nolint:gosec // enum value fits int16
			return fmt.Errorf("upsert conversation: %w", err)
		}

		// 2b. Ensure user_conversations records exist for all participants.
		if err := c.ensureMembers(ctx, env.ConversationId); err != nil {
			return fmt.Errorf("ensure members: %w", err)
		}

		// 2c. Auto-advance sender's last_read_message_id — the sender
		// implicitly "reads" their own message.
		if err := c.conversations.UpdateSenderLastRead(ctx, env.ConversationId, env.SenderId, env.MessageId); err != nil {
			kxlog.Warn("auto-update sender last_read", zap.Error(err))
		}

		// 3. Restore soft-deleted members only for new messages.
		if err := c.conversations.RestoreDeletedMembers(ctx, env.ConversationId); err != nil {
			kxlog.Warn("restore deleted members", zap.Error(err))
		}
	}

	// 4. Query member list and publish UpdateEvent for each member.
	memberIDs, err := c.conversations.ListMemberIDs(ctx, env.ConversationId)
	if err != nil {
		return fmt.Errorf("list members: %w", err)
	}

	kxlog.Debug("msg consumer: fan-out",
		zap.Int64("conversation_id", env.ConversationId),
		zap.Int64("message_id", env.MessageId),
		zap.Int32("sender_id", env.SenderId),
		zap.Int("member_count", len(memberIDs)),
		zap.Any("member_ids", memberIDs),
	)

	// Agent messages are delivered explicitly by the grant operation.
	if env.SenderId > 0 {
		rows, e := c.conversations.pool.Query(ctx, "SELECT id FROM users WHERE id=ANY($1) AND NOT retired AND (account_type=1 OR id=$2)", memberIDs, env.SenderId)
		if e != nil {
			return e
		}
		memberIDs, e = pgx.CollectRows(rows, pgx.RowTo[int32])
		if e != nil {
			return e
		}
	}
	for _, uid := range memberIDs {
		update := &natsv1.UpdateEvent{
			UserId: uid,
			Update: &sharedv1.SnUpdate{
				Update: &sharedv1.SnUpdate_MessageEnvelope{
					MessageEnvelope: env,
				},
			},
		}
		kxlog.Debug("msg consumer: publishing update",
			zap.Int32("target_user_id", uid),
			zap.Int64("message_id", env.MessageId),
		)
		if err := c.pub.PublishUpdate(ctx, uid, update); err != nil {
			kxlog.Error("publish UpdateEvent",
				zap.Int32("user_id", uid),
				zap.Int64("message_id", env.MessageId),
				zap.Error(err),
			)
		}
	}

	return nil
}

// ensureMembers creates user_conversations records for all participants
// of a conversation. For PRIVATE chats the two user IDs are decoded
// from the conversation ID; for GROUP chats they come from group_members.
func (c *MessageConsumer) ensureMembers(ctx context.Context, conversationID int64) error {
	userA, userB := model.ConversationUserIDs(conversationID)
	if userA != 0 {
		// PRIVATE
		if err := c.conversations.EnsureMember(ctx, conversationID, userA); err != nil {
			return err
		}
		return c.conversations.EnsureMember(ctx, conversationID, userB)
	}
	// GROUP: sync from group_members table.
	return c.conversations.EnsureGroupMembers(ctx, conversationID, int32(conversationID)) //nolint:gosec
}
