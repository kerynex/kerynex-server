// Package worker implements Worker process consumers.
package worker

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kerynex/kerynex-server/internal/storage"
	"github.com/kerynex/kerynex-x/kxlog"
	"io"
	"net/http"
	"strconv"
	"time"

	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	natsv1 "github.com/kerynex/kerynex-server/pkg/proto/interservice/nats/v1"
	"github.com/nats-io/nats.go"
	"go.uber.org/zap"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const (
	webhookTimeout    = 10 * time.Second
	webhookMaxDeliver = 10
	webhookAckWait    = 120 * time.Second
)

// WebhookConsumer consumes AgentPushEvent from the AGENT_PUSH stream
// and executes Webhook HTTP POST delivery. The request body is an
// api.v1.Update message serialized as protojson.
type WebhookConsumer struct {
	pg     *pgxpool.Pool
	client *http.Client
	sub    *nats.Subscription
}

// NewWebhookConsumer creates a new webhook consumer.
func NewWebhookConsumer(pg *pgxpool.Pool) *WebhookConsumer {
	return &WebhookConsumer{pg: pg,
		client: &http.Client{
			Timeout: webhookTimeout,
			// Only the registered endpoint may receive this signed payload.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// Start subscribes to the AGENT_PUSH stream.
func (c *WebhookConsumer) Start(js nats.JetStreamContext) error {
	sub, err := js.QueueSubscribe(
		"push.agent.*",
		"worker-agent-push",
		c.handle,
		nats.Durable("worker-agent-push"),
		nats.ManualAck(),
		nats.MaxDeliver(webhookMaxDeliver),
		nats.AckWait(webhookAckWait),
	)
	if err != nil {
		return fmt.Errorf("subscribe push.agent.*: %w", err)
	}
	c.sub = sub
	return nil
}

// Stop drains the subscription.
func (c *WebhookConsumer) Stop() error {
	if c.sub != nil {
		return c.sub.Drain()
	}
	return nil
}

func (c *WebhookConsumer) handle(msg *nats.Msg) {
	meta, _ := msg.Metadata()
	var numDelivered uint64
	if meta != nil {
		numDelivered = meta.NumDelivered
	}

	// Poison pill protection: discard after MaxDeliver attempts.
	if numDelivered >= webhookMaxDeliver {
		kxlog.Error("webhook consumer: max delivery reached, discarding",
			zap.Uint64("num_delivered", numDelivered),
		)
		_ = msg.Ack()
		return
	}

	var event natsv1.AgentPushEvent
	if err := proto.Unmarshal(msg.Data, &event); err != nil {
		kxlog.Error("webhook consumer: unmarshal failed", zap.Error(err))
		_ = msg.Ack()
		return
	}

	if event.WebhookUrl == "" {
		_ = msg.Ack()
		return
	}

	kxlog.Info("webhook consumer: delivering",
		zap.Int32("agent_user_id", event.AgentUserId),
		zap.Uint64("num_delivered", numDelivered),
	)

	status, err := c.deliver(&event)
	if err != nil {
		kxlog.Error("webhook delivery failed",
			zap.Int32("agent_user_id", event.AgentUserId),
			zap.Int16("status", status),
			zap.Uint64("num_delivered", numDelivered),
		)
		_ = msg.Nak()
		return
	}

	if status == 0 {
		_ = msg.Ack()
		return
	}
	kxlog.Info("webhook delivered",
		zap.Int32("agent_user_id", event.AgentUserId),
	)

	_ = msg.Ack()
}

// buildUpdate constructs an api.v1.Update from an AgentPushEvent,
// extracting sn_update or non_sn_update plus related entities.
func buildUpdate(event *natsv1.AgentPushEvent) *apiv1.Update {
	update := &apiv1.Update{
		Users:  event.RelatedUsers,
		Groups: event.RelatedGroups,
	}
	switch u := event.Update.(type) {
	case *natsv1.AgentPushEvent_SnUpdate:
		update.Update = &apiv1.Update_SnUpdate{SnUpdate: u.SnUpdate}
	case *natsv1.AgentPushEvent_NonSnUpdate:
		update.Update = &apiv1.Update_NonSnUpdate{NonSnUpdate: u.NonSnUpdate}
	default:
		return nil
	}
	return update
}

func (c *WebhookConsumer) deliver(event *natsv1.AgentPushEvent) (int16, error) {
	update := buildUpdate(event)
	if update == nil {
		return 0, nil
	}

	body, err := protojson.Marshal(update)
	if err != nil {
		return 0, fmt.Errorf("marshal update: %w", err)
	}

	now := strconv.FormatInt(time.Now().Unix(), 10)
	signature := computeSignature(event.SecretKey, now, body)

	// Try once, then one immediate retry for transient failures.
	// Persistent failures are retried by NATS redelivery (NAK +
	// AckWait backoff), avoiding long in-handler sleeps that block
	// the consumer goroutine.
	attempt := func() (int16, error) {
		ctx, cancel := context.WithTimeout(context.Background(), webhookTimeout)
		defer cancel()
		envelope := event.GetSnUpdate().GetMessageEnvelope()
		if envelope == nil {
			envelope = event.GetNonSnUpdate().GetMessageEnvelope()
		}
		// Queued card actions and membership events can outlive endpoint changes too.
		var current bool
		if err := c.pg.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM agent_profiles
			WHERE user_id=$1 AND status=1 AND delivery_mode=1 AND webhook_url=$2 AND secret_key=$3)`,
			event.AgentUserId, event.WebhookUrl, event.SecretKey).Scan(&current); err != nil || !current {
			return 0, err
		}
		ok, err := storage.AgentVisible(ctx, c.pg, event.AgentUserId, envelope)
		if !ok || err != nil {
			return 0, err
		}
		return c.doPost(event.WebhookUrl, body, now, signature)
	}
	status, err := attempt()
	if err == nil {
		return status, nil
	}
	kxlog.Warn("webhook first attempt failed, retrying once",
		zap.Int32("agent_user_id", event.AgentUserId),
		zap.Int16("status", status),
	)
	return attempt()
}

func (c *WebhookConsumer) doPost(url string, body []byte, timestamp, signature string) (int16, error) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Kerynex-Signature", "sha256="+signature)
	req.Header.Set("X-Kerynex-Timestamp", timestamp)

	resp, err := c.client.Do(req)
	if err != nil {
		return 0, err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()

	status := int16(resp.StatusCode) //nolint:gosec
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return status, nil
	}
	return status, fmt.Errorf("webhook returned status %d", resp.StatusCode)
}

func computeSignature(secret, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(body)
	return fmt.Sprintf("%x", mac.Sum(nil))
}
