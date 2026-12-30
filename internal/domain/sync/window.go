package sync

import (
	"errors"
	"fmt"

	"github.com/nats-io/nats.go"
)

// QueueSubscribe invokes the handler serially on each subscription. JetStream
// starts AckWait on delivery, even while a message is waiting in the client.
// Leave the backlog on the server instead of expiring queued deliveries.
const maxInFlight = 32

func deliveryWindow(js nats.JetStreamManager, stream, durable string) (int, error) {
	info, err := js.ConsumerInfo(stream, durable)
	if errors.Is(err, nats.ErrConsumerNotFound) {
		return maxInFlight, nil
	}
	if err != nil {
		return 0, fmt.Errorf("inspect consumer %s: %w", durable, err)
	}
	cfg := info.Config
	if cfg.Durable != durable || cfg.DeliverGroup != durable {
		return 0, fmt.Errorf("unexpected owner for consumer %s", durable)
	}
	if cfg.MaxAckPending > 0 && cfg.MaxAckPending <= maxInFlight {
		return cfg.MaxAckPending, nil
	}

	// Preserve the cursor, outstanding acknowledgments and any deployment
	// settings. Recreating a consumer can drop messages under InterestPolicy.
	cfg.MaxAckPending = maxInFlight
	if _, err = js.UpdateConsumer(stream, &cfg); err != nil {
		return 0, fmt.Errorf("bound deliveries for %s: %w", durable, err)
	}
	return maxInFlight, nil
}
