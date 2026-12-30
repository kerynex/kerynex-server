package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-x/agentic"
	"github.com/kerynex/kerynex-x/kxutil"
)

type captureChannel struct {
	agentic.Channel
	sent []*agentic.SendMessageRequest
	err  error
}

func (c *captureChannel) SendMessage(_ context.Context, req *agentic.SendMessageRequest) (*agentic.SendMessageResult, error) {
	c.sent = append(c.sent, req)
	return &agentic.SendMessageResult{}, c.err
}

func TestManagementScope(t *testing.T) {
	ctx := context.Background()
	ch := &captureChannel{}
	var calls int
	handle := privateManagement(7, func(context.Context, *agentic.IncomingUpdate) error { calls++; return nil })
	for _, card := range []bool{false, true} {
		for _, id := range []int64{0, 12, kxutil.PrivateConversationID(8, 9), kxutil.PrivateConversationID(7, 9), kxutil.PrivateConversationID(7, 8)} {
			u := &agentic.IncomingUpdate{UserID: 8, ConversationID: id, Channel: ch, Text: "/token example"}
			if card {
				u.CardAction = &sharedv1.CardActionPayload{}
			}
			before := calls
			if err := handle(ctx, u); err != nil || (calls > before) != (id == kxutil.PrivateConversationID(7, 8)) {
				t.Fatal("incorrect management scope")
			}
		}
	}
	if len(ch.sent) != 0 || calls != 2 {
		t.Fatal("unexpected routing")
	}
}

func TestCredentialInput(t *testing.T) {
	ch := &captureChannel{}
	handle := privateManagement(7, func(context.Context, *agentic.IncomingUpdate) error { t.Fatal("credential sent to router"); return nil })
	for _, prefix := range []string{"kxa_", "kxr_", "kxs_", "Secret Key: ", "secret_key="} {
		text := prefix + strings.Repeat("a", 43)
		u := &agentic.IncomingUpdate{UserID: 8, ConversationID: kxutil.PrivateConversationID(7, 8), Channel: ch, Text: text}
		before := len(ch.sent)
		if err := handle(context.Background(), u); err != nil || len(ch.sent) != before+1 || strings.Contains(ch.sent[before].Body.GetMarkdown().GetRawMarkdown(), text) {
			t.Fatal("unsafe warning")
		}
	}
}

func TestPrivateReply(t *testing.T) {
	for _, fail := range []bool{false, true} {
		const marker = "private-reply-marker"
		ch := &captureChannel{}
		if fail {
			ch.err = errors.New(marker)
		}
		id := kxutil.PrivateConversationID(7, 8)
		ctx := agentic.WithChannel(agentic.WithConversationID(context.Background(), id), ch)
		result := privateReply(ctx, marker)
		if len(ch.sent) != 1 || ch.sent[0].ConversationID != id || ch.sent[0].Body.GetMarkdown().GetRawMarkdown() != marker {
			t.Fatal("incorrect private delivery")
		}
		if !result.StopTurn || result.IsError != fail || strings.Contains(result.Content, marker) {
			t.Fatal("unsafe tool output")
		}
	}
}
