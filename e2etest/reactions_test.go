//go:build e2e

package e2etest

import (
	"context"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/require"
	"math/rand/v2"
	"testing"
	"time"
)

func TestMessageReactionsLifecycle(t *testing.T) {
	ctx := context.Background()
	a, ta := env.RegisterUser(t)
	b, tb := env.RegisterUser(t)
	conv := env.MakeFriends(t, ta, tb, a, b)
	sent, err := env.Message.SendMessage(ctx, WithAuth(ta, &apiv1.SendMessageRequest{ConversationId: conv, ClientMessageId: rand.Int64N(1<<62) + 1, Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "reaction lifecycle verification"}}}})) //nolint:gosec
	require.NoError(t, err)
	id := sent.Msg.MessageId
	require.Eventually(t, func() bool {
		_, err := env.Message.GetMessage(ctx, WithAuth(ta, &apiv1.GetMessageRequest{ConversationId: conv, MessageId: id}))
		return err == nil
	}, 10*time.Second, 200*time.Millisecond)
	before, err := env.Conversation.GetConversation(ctx, WithAuth(ta, &apiv1.GetConversationRequest{ConversationId: conv}))
	require.NoError(t, err)
	state, err := env.Sync.GetCurrentState(ctx, WithAuth(ta, &apiv1.GetCurrentStateRequest{}))
	require.NoError(t, err)
	req := &apiv1.SetMessageReactionRequest{ConversationId: conv, MessageId: id, Emoji: "👍"}
	first, err := env.Message.SetMessageReaction(ctx, WithAuth(tb, req))
	require.NoError(t, err)
	repeat, err := env.Message.SetMessageReaction(ctx, WithAuth(tb, req))
	require.NoError(t, err)
	require.Equal(t, first.Msg.Reactions.State.Revision, repeat.Msg.Reactions.State.Revision)
	require.Equal(t, int32(1), first.Msg.Reactions.State.Counts[0].Count)
	require.Equal(t, []string{"👍"}, first.Msg.Reactions.SelectedEmojis)
	author, err := env.Message.GetMessage(ctx, WithAuth(ta, &apiv1.GetMessageRequest{ConversationId: conv, MessageId: id}))
	require.NoError(t, err)
	require.Empty(t, author.Msg.Message.Reactions.SelectedEmojis)
	page, err := env.Message.ListMessageReactors(ctx, WithAuth(ta, &apiv1.ListMessageReactorsRequest{ConversationId: conv, MessageId: id, Emoji: "👍", Limit: 1}))
	require.NoError(t, err)
	require.Len(t, page.Msg.Users, 1)
	require.Equal(t, b, page.Msg.Users[0].UserId)
	require.Eventually(t, func() bool {
		diff, err := env.Sync.GetDifference(ctx, WithAuth(ta, &apiv1.GetDifferenceRequest{Sn: state.Msg.State.LatestSn}))
		if err != nil {
			return false
		}
		for _, update := range diff.Msg.Updates {
			if reaction := update.GetMessageReactionsChanged(); reaction != nil && reaction.GetState().GetMessageId() == id {
				return reaction.ActorId == b && len(reaction.ActorSelectedEmojis) == 1
			}
		}
		return false
	}, 15*time.Second, 300*time.Millisecond)
	after, err := env.Conversation.GetConversation(ctx, WithAuth(ta, &apiv1.GetConversationRequest{ConversationId: conv}))
	require.NoError(t, err)
	require.Equal(t, before.Msg.Conversation.LastMessageId, after.Msg.Conversation.LastMessageId)
	require.Equal(t, before.Msg.Conversation.LastMessageTime, after.Msg.Conversation.LastMessageTime)
	removed, err := env.Message.RemoveMessageReaction(ctx, WithAuth(tb, &apiv1.RemoveMessageReactionRequest{ConversationId: conv, MessageId: id, Emoji: "👍"}))
	require.NoError(t, err)
	require.Empty(t, removed.Msg.Reactions.State.Counts)
	_, err = env.Message.RecallMessage(ctx, WithAuth(ta, &apiv1.RecallMessageRequest{ConversationId: conv, MessageId: id}))
	require.NoError(t, err)
	_, err = env.Message.SetMessageReaction(ctx, WithAuth(tb, req))
	require.Error(t, err)
}
