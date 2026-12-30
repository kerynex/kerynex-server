package worker

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/nats-io/nats.go"
	natsv1 "github.com/kerynex/kerynex-server/pkg/proto/interservice/nats/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-x/kxlog"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

const (
	offlinePushMaxDeliver = 8
	offlinePushAckWait    = 45 * time.Second
	offlinePushRetryDelay = 5 * time.Second
	offlinePushDBTimeout  = 10 * time.Second
)

type offlinePushSender interface {
	Send(context.Context, *natsv1.OfflinePushEvent) error
}

type pushTokenCleaner interface {
	ClearPushTokenIfMatches(context.Context, int32, string, string) error
}

// OfflinePushConsumer consumes durable offline push tasks and dispatches FCM.
type OfflinePushConsumer struct {
	sender  offlinePushSender
	cleaner pushTokenCleaner
	sub     *nats.Subscription
}

// NewOfflinePushConsumer creates a consumer for configured remote push senders.
func NewOfflinePushConsumer(sender offlinePushSender, cleaner pushTokenCleaner) *OfflinePushConsumer {
	return &OfflinePushConsumer{sender: sender, cleaner: cleaner}
}

// Start subscribes to all offline push tasks with a durable worker queue.
func (c *OfflinePushConsumer) Start(js nats.JetStreamContext) error {
	sub, err := js.QueueSubscribe(
		"push.offline.>",
		"worker-offline-push",
		c.handle,
		nats.Durable("worker-offline-push"),
		nats.ManualAck(),
		nats.MaxDeliver(offlinePushMaxDeliver),
		nats.AckWait(offlinePushAckWait),
	)
	if err != nil {
		return fmt.Errorf("subscribe push.offline.>: %w", err)
	}
	c.sub = sub
	return nil
}

// Stop drains the subscription.
func (c *OfflinePushConsumer) Stop() error {
	if c.sub != nil {
		return c.sub.Drain()
	}
	return nil
}

func (c *OfflinePushConsumer) handle(msg *nats.Msg) {
	meta, _ := msg.Metadata()
	var numDelivered uint64
	if meta != nil {
		numDelivered = meta.NumDelivered
	}
	if numDelivered > offlinePushMaxDeliver {
		kxlog.Error("offline push: max delivery reached, discarding",
			zap.Uint64("num_delivered", numDelivered),
		)
		_ = msg.Ack()
		return
	}

	var event natsv1.OfflinePushEvent
	if err := proto.Unmarshal(msg.Data, &event); err != nil {
		kxlog.Error("offline push: unmarshal failed", zap.Error(err))
		_ = msg.Ack()
		return
	}
	if event.PushToken == nil || event.PushToken.Platform != sharedv1.PushPlatform_PUSH_PLATFORM_FCM {
		kxlog.Warn("offline push: unsupported platform",
			zap.Int32("recipient_id", event.RecipientId),
			zap.String("device_id", event.DeviceId),
		)
		_ = msg.Ack()
		return
	}

	err := c.sender.Send(context.Background(), &event)
	if err == nil {
		kxlog.Info("offline push delivered",
			zap.Int32("recipient_id", event.RecipientId),
			zap.String("device_id", event.DeviceId),
		)
		_ = msg.Ack()
		return
	}

	if errors.Is(err, ErrInvalidPushRegistration) {
		ctx, cancel := context.WithTimeout(context.Background(), offlinePushDBTimeout)
		defer cancel()
		if clearErr := c.cleaner.ClearPushTokenIfMatches(
			ctx,
			event.RecipientId,
			event.DeviceId,
			event.PushToken.Token,
		); clearErr != nil {
			kxlog.Error("offline push: clear invalid FID failed",
				zap.Int32("recipient_id", event.RecipientId),
				zap.String("device_id", event.DeviceId),
				zap.Error(clearErr),
			)
			_ = msg.NakWithDelay(offlinePushRetryDelay)
			return
		}
		kxlog.Warn("offline push: removed invalid FID",
			zap.Int32("recipient_id", event.RecipientId),
			zap.String("device_id", event.DeviceId),
		)
		_ = msg.Ack()
		return
	}

	kxlog.Error("offline push delivery failed",
		zap.Int32("recipient_id", event.RecipientId),
		zap.String("device_id", event.DeviceId),
		zap.Uint64("num_delivered", numDelivered),
		zap.Error(err),
	)
	_ = msg.NakWithDelay(offlinePushRetryDelay)
}
