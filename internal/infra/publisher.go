package infra

import (
	"context"
	"encoding/base64"
	"fmt"

	natsv1 "github.com/kerynex/kerynex-server/pkg/proto/interservice/nats/v1"
	"github.com/kerynex/kerynex-x/kxlog"
	"github.com/nats-io/nats.go"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

// Publisher provides typed methods for publishing events to NATS
// JetStream. Each method maps to one of the streams.
// Agent WebSocket pushes use PublishOnlinePush (same as users);
// Agent webhook pushes use PublishAgentPush.
type Publisher struct {
	js nats.JetStreamContext
}

// NewPublisher creates a new NATS event publisher.
func NewPublisher(js nats.JetStreamContext) *Publisher {
	return &Publisher{js: js}
}

// PublishMessage publishes a MessageEvent to msg.{conversationID}.
// Used by Server for SendMessage, EditMessage, RecallMessage.
func (p *Publisher) PublishMessage(ctx context.Context, conversationID int64, event *natsv1.MessageEvent) error {
	return p.publish(ctx, fmt.Sprintf("msg.%d", conversationID), event)
}

// PublishUpdate publishes an UpdateEvent to update.{userID}.
// Used by Server for non-message SnUpdates and by Sync after
// processing a MessageEvent.
func (p *Publisher) PublishUpdate(ctx context.Context, userID int32, event *natsv1.UpdateEvent) error {
	return p.publish(ctx, fmt.Sprintf("update.%d", userID), event)
}

// OnlineSubject keeps client-generated device IDs in one literal subject token.
func OnlineSubject(userID int32, deviceID string) string {
	return fmt.Sprintf("push.online.%d.%s", userID, base64.RawURLEncoding.EncodeToString([]byte(deviceID)))
}

// PublishOnlinePush publishes an OnlinePushEvent to push.online.{userID}.{deviceID}.
// Used by Sync for SnUpdate pushes, by Server for stream DELTA and
// kick events, and by Gateway for agent kick signals. Agent WebSocket
// connections use device_id "default".
func (p *Publisher) PublishOnlinePush(ctx context.Context, userID int32, deviceID string, event *natsv1.OnlinePushEvent) error {
	return p.publish(ctx, OnlineSubject(userID, deviceID), event)
}

// PublishOfflinePush publishes an OfflinePushEvent to
// push.offline.{userID}.{deviceID}. Worker consumes the durable task and
// dispatches it through the device platform's remote notification service.
func (p *Publisher) PublishOfflinePush(ctx context.Context, userID int32, deviceID string, event *natsv1.OfflinePushEvent) error {
	return p.publish(ctx, fmt.Sprintf("push.offline.%d.%s", userID, deviceID), event)
}

// PublishAgentPush publishes an AgentPushEvent to push.agent.{agentUserID}.
// Used by Sync for webhook-mode agent pushes (SnUpdate/NonSnUpdate)
// and by Server for CardAction NonSnUpdate.
func (p *Publisher) PublishAgentPush(ctx context.Context, agentUserID int32, event *natsv1.AgentPushEvent) error {
	return p.publish(ctx, fmt.Sprintf("push.agent.%d", agentUserID), event)
}

// PublishReservedReply suppresses duplicate submissions when JetStream accepted
// the original event but the publisher lost its acknowledgement.
func (p *Publisher) PublishReservedReply(ctx context.Context, conversationID int64, event *natsv1.MessageEvent) error {
	key := fmt.Sprintf("follow:%d:%d", conversationID, event.Envelope.MessageId)
	return p.publish(ctx, fmt.Sprintf("msg.%d", conversationID), event, nats.MsgId(key))
}

func (p *Publisher) publish(ctx context.Context, subject string, msg proto.Message, opts ...nats.PubOpt) error {
	data, err := proto.Marshal(msg)
	if err != nil {
		return fmt.Errorf("marshal event for %s: %w", subject, err)
	}
	ack, err := p.js.Publish(subject, data, append(opts, nats.Context(ctx))...)
	if err != nil {
		kxlog.Error("nats publish failed",
			zap.String("subject", subject),
			zap.Int("bytes", len(data)),
			zap.Error(err),
		)
		return fmt.Errorf("publish to %s: %w", subject, err)
	}
	kxlog.Debug("nats published",
		zap.String("subject", subject),
		zap.Uint64("seq", ack.Sequence),
		zap.String("stream", ack.Stream),
		zap.Int("bytes", len(data)),
	)
	return nil
}
