//go:build e2e

package e2etest

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
)

// TestAgent_WebhookEcho verifies the basic webhook echo flow:
//  1. setupTestAgent creates agent + webhook
//  2. User sends message to agent
//  3. Webhook receives MESSAGE event (HMAC signature verified)
//  4. Webhook echoes reply
//  5. User receives echo via WS
func TestAgent_WebhookEcho(t *testing.T) {
	ctx := context.Background()
	agent := setupTestAgent(t)

	// Configure echo handler.
	agentClient := env.Message
	agent.webhook.mu.Lock()
	agent.webhook.onMessage = func(msg *sharedv1.MessageEnvelope) {
		text := extractText(msg.Body)
		if text == "" || msg.SenderId == agent.agentUserID {
			return
		}
		_, _ = agentClient.SendMessage(ctx, withAgentAuth(agent.token, &apiv1.SendMessageRequest{
			ConversationId:  msg.ConversationId,
			ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
			Body: &sharedv1.MessageBody{
				Type:    sharedv1.MessageType_MESSAGE_TYPE_TEXT,
				Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: fmt.Sprintf("Echo: %s", text)}},
			},
		}))
	}

	agent.webhook.mu.Unlock()

	// The automatic greeting can be delivered before the webhook is configured.
	// Match the exact post-registration message instead of waiting for the greeting.
	sent, err := env.Message.SendMessage(ctx, WithAuth(agent.userToken, &apiv1.SendMessageRequest{
		ConversationId:  agent.convID,
		ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{
			Type:    sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "Hello Agent!"}},
		},
	}))
	require.NoError(t, err)
	shareTest(t, agent.userToken, agent.convID, sent.Msg.MessageId, agent.agentUserID, false)

	// Verify webhook received the message.
	received := agent.webhook.waitForUpdate(t, 15*time.Second, func(u *apiv1.Update) bool {
		e := u.GetSnUpdate().GetMessageEnvelope()
		return e != nil && e.ConversationId == agent.convID && e.MessageId == sent.Msg.MessageId && e.SenderId == agent.userID
	})
	receivedMsg := received.GetSnUpdate().GetMessageEnvelope()
	require.NotNil(t, receivedMsg)
	assert.Equal(t, "Hello Agent!", extractText(receivedMsg.Body))

	// Verify user receives echo reply via WS.
	echoUpdate := agent.ws.WaitForSnUpdate(15*time.Second, func(sn *sharedv1.SnUpdate) bool {
		e := sn.GetMessageEnvelope()
		return e != nil && e.SenderId == agent.agentUserID && e.ConversationId == agent.convID &&
			strings.HasPrefix(extractText(e.Body), "Echo:")
	})
	echoText := extractText(echoUpdate.GetMessageEnvelope().Body)
	assert.Equal(t, "Echo: Hello Agent!", echoText)
}

// ── helpers ──

func extractText(body *sharedv1.MessageBody) string {
	if body == nil {
		return ""
	}
	switch c := body.Content.(type) {
	case *sharedv1.MessageBody_Text:
		return c.Text.Text
	case *sharedv1.MessageBody_Markdown:
		return c.Markdown.RawMarkdown
	case *sharedv1.MessageBody_Card:
		return c.Card.GetFallbackText()
	case *sharedv1.MessageBody_Stream:
		return c.Stream.GetAccumulatedText()
	default:
		return ""
	}
}

func withAgentAuth[T any](token string, msg *T) *connect.Request[T] {
	req := connect.NewRequest(msg)
	req.Header().Set("Authorization", "Bearer "+token)
	return req
}

// ── test webhook server ──

type testWebhookServer struct {
	listener     net.Listener
	server       *http.Server
	secret       string
	onMessage    func(*sharedv1.MessageEnvelope)
	onCardAction func(*sharedv1.CardActionPayload)

	mu     sync.Mutex
	events []*apiv1.Update
	notify chan struct{}
}

func newTestWebhookServer(t *testing.T, secret string) *testWebhookServer {
	t.Helper()
	// Bind only the address advertised to the isolated test network.
	var listener net.ListenConfig
	lis, err := listener.Listen(t.Context(), "tcp4", net.JoinHostPort(discoverContainerIP(), "0"))
	require.NoError(t, err)

	s := &testWebhookServer{
		listener: lis,
		secret:   secret,
		notify:   make(chan struct{}, 64),
	}
	s.server = &http.Server{Handler: s, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = s.server.Serve(lis) }()
	return s
}

// externalURL returns the webhook URL reachable from other containers
// in the Docker network. Uses the container's actual IP address for
// reliable DNS-independent resolution.
func (s *testWebhookServer) externalURL() string {
	_, port, _ := net.SplitHostPort(s.listener.Addr().String())
	host := discoverContainerIP()
	return fmt.Sprintf("http://%s:%s/webhook", host, port)
}

// discoverContainerIP returns this container's IP on the Docker network.
// Falls back to 127.0.0.1 for local (non-Docker) runs.
func discoverContainerIP() string {
	// In Docker, the container has a non-loopback interface with a 172.x IP.
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return "127.0.0.1"
	}
	for _, addr := range addrs {
		if ipNet, ok := addr.(*net.IPNet); ok && !ipNet.IP.IsLoopback() && ipNet.IP.To4() != nil {
			return ipNet.IP.String()
		}
	}
	return "127.0.0.1"
}

func (s *testWebhookServer) close() {
	_ = s.server.Close()
}

func (s *testWebhookServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))

	// Verify signature if secret is set.
	if s.secret != "" {
		sig := r.Header.Get("X-Kerynex-Signature")
		ts := r.Header.Get("X-Kerynex-Timestamp")
		mac := hmac.New(sha256.New, []byte(s.secret))
		mac.Write([]byte(ts))
		mac.Write([]byte("."))
		mac.Write(body)
		expected := fmt.Sprintf("sha256=%x", mac.Sum(nil))
		if sig != expected {
			http.Error(w, "bad signature", http.StatusUnauthorized)
			return
		}
	}

	var update apiv1.Update
	if err := protojson.Unmarshal(body, &update); err != nil {
		http.Error(w, "bad payload", http.StatusBadRequest)
		return
	}

	w.WriteHeader(http.StatusOK)

	s.mu.Lock()
	s.events = append(s.events, &update)
	onMessage := s.onMessage
	s.mu.Unlock()
	select {
	case s.notify <- struct{}{}:
	default:
	}

	// Dispatch message callback.
	if msg := update.GetSnUpdate().GetMessageEnvelope(); msg != nil && onMessage != nil {
		go onMessage(msg)
	}

	// Dispatch card action.
	if ca := update.GetNonSnUpdate().GetCardAction(); ca != nil && s.onCardAction != nil {
		go s.onCardAction(ca)
	}
}

// waitForUpdate waits for an update matching the predicate.
func (s *testWebhookServer) waitForUpdate(t *testing.T, timeout time.Duration, match func(*apiv1.Update) bool) *apiv1.Update {
	t.Helper()
	deadline := time.After(timeout)
	for {
		s.mu.Lock()
		for i, e := range s.events {
			if match(e) {
				s.events = append(s.events[:i], s.events[i+1:]...)
				s.mu.Unlock()
				return e
			}
		}
		s.mu.Unlock()
		select {
		case <-s.notify:
		case <-deadline:
			t.Fatalf("timeout waiting for matching webhook update")
			return nil
		}
	}
}

// drainEvents returns all currently buffered events and clears the buffer.
func (s *testWebhookServer) drainEvents() []*apiv1.Update {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.events
	s.events = nil
	return out
}
