//go:build e2e && scale

package e2etest

import (
	"testing"
	"time"

	api "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	shared "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/require"
)

// Run in an isolated stack. This exercise creates 100 disposable accounts.
func TestActivityScale(t *testing.T) {
	ctx := t.Context()
	var ids [100]int32
	var tokens [100]string
	for i := range 99 {
		ids[i], tokens[i] = env.RegisterUser(t)
	}
	phone := RandomPhone()
	ids[99], tokens[99] = env.RegisterUserWithDevice(t, phone, "first")
	second := env.LoginDevice(t, phone, "second")
	g, err := env.Group.CreateGroup(ctx, WithAuth(tokens[0], &api.CreateGroupRequest{Name: "activity scale", MemberIds: ids[1:]}))
	require.NoError(t, err)
	conv := int64(g.Msg.Group.GroupId)
	root := activitySend(t, tokens[0], conv, 1)
	mark := func(token string, id int64) {
		_, err := env.Conversation.MarkAsRead(ctx, WithAuth(token, &api.MarkAsReadRequest{ConversationId: conv, UpToMessageId: id}))
		require.NoError(t, err)
	}
	unread := func(token string) int64 {
		c, err := env.Conversation.GetConversation(ctx, WithAuth(token, &api.GetConversationRequest{ConversationId: conv}))
		require.NoError(t, err)
		return c.Msg.Conversation.LastMessageId - c.Msg.Conversation.LastReadMessageId
	}
	for _, token := range tokens[3:] {
		mark(token, root)
	}
	send := func(i int) int64 {
		m, err := env.Message.SendMessage(ctx, WithAuth(tokens[i%3], &api.SendMessageRequest{ConversationId: conv, ClientMessageId: int64(i + 2), ReplyToMessageId: &root, Body: &shared.MessageBody{Type: shared.MessageType_MESSAGE_TYPE_TEXT, Content: &shared.MessageBody_Text{Text: &shared.TextContent{Text: "thread"}}}}))
		require.NoError(t, err)
		return m.Msg.MessageId
	}
	var last int64
	start := time.Now()
	for i := range 200 {
		last = send(i)
	}
	t.Logf("200 replies in %s", time.Since(start))
	require.Equal(t, root+200, last)
	require.Eventually(t, func() bool { return unread(tokens[99]) == 200 }, 15*time.Second, time.Millisecond*100)
	for _, token := range tokens[3:] {
		require.EqualValues(t, 200, unread(token))
	}
	confirm := func(token string, id int64) {
		_, err := env.Activity.ConfirmActivity(ctx, WithAuth(token, &api.ConfirmActivityRequest{ConversationId: conv, ReadThrough: id}))
		require.NoError(t, err)
	}
	mark(tokens[99], last)
	start = time.Now()
	for _, token := range tokens[3:] {
		confirm(token, last)
	}
	t.Logf("97 foreground confirmations in %s", time.Since(start))
	confirm(second, last)
	confirm(second, root)
	query := func(after int32) *api.GetReceiptsResponse {
		v, err := env.Activity.GetReceipts(ctx, WithAuth(tokens[1], &api.GetReceiptsRequest{ConversationId: conv, MessageIds: []int64{last}, ListForId: last, AfterUserId: after}))
		require.NoError(t, err)
		return v.Msg
	}
	start = time.Now()
	a := query(0)
	require.Len(t, a.Receipts, 1)
	require.EqualValues(t, 97, a.Receipts[0].ReadCount)
	require.Len(t, a.Readers, 50)
	b := query(a.NextUserId)
	require.Len(t, b.Readers, 47)
	require.Zero(t, b.NextUserId)
	require.Greater(t, b.Readers[0].UserId, a.NextUserId)
	t.Logf("two reader pages in %s", time.Since(start))
	require.Zero(t, unread(second))
	send(200)
	require.Eventually(t, func() bool { return unread(tokens[99]) == 1 }, 10*time.Second, time.Millisecond*100)
	require.EqualValues(t, 201, unread(tokens[98]))
}
