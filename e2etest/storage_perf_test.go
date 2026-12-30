//go:build e2e && storageperf

package e2etest

import (
	"slices"
	"strings"
	"testing"
	"time"

	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/require"
)

// TestStorageDelivery measures a single outstanding message on an established
// connection. Run only against a disposable stack with a dedicated database.
func TestStorageDelivery(t *testing.T) {
	a, sender := env.RegisterUser(t)
	b, receiver := env.RegisterUserWithDevice(t, RandomPhone(), "perf-receiver")
	conv := env.MakeFriends(t, sender, receiver, a, b)
	ws := ConnectWS(t, env.GatewayWSURL, receiver, "perf-receiver")
	const warmup, count = 32, 256
	text := strings.Repeat("x", 512)
	deliveries := make([]time.Duration, 0, count)
	for i := range warmup + count {
		req := WithAuth(sender, &apiv1.SendMessageRequest{
			ConversationId: conv, ClientMessageId: int64(i + 1),
			Body: &sharedv1.MessageBody{
				Type:    sharedv1.MessageType_MESSAGE_TYPE_TEXT,
				Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: text}},
			},
		})
		start := time.Now()
		sent, err := env.Message.SendMessage(t.Context(), req)
		require.NoError(t, err)
		received := ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			m := sn.GetMessageEnvelope()
			return m != nil && m.ConversationId == conv && m.MessageId == sent.Msg.MessageId
		})
		elapsed := time.Since(start)
		m := received.GetMessageEnvelope()
		require.Equal(t, req.Msg.ClientMessageId, m.ClientMessageId)
		require.Equal(t, text, m.Body.GetText().GetText())
		if i >= warmup {
			deliveries = append(deliveries, elapsed)
		}
	}
	slices.Sort(deliveries)
	t.Logf("delivery n=%d p50_us=%d p95_us=%d", count, deliveries[count/2].Microseconds(), deliveries[count*95/100].Microseconds())
}
