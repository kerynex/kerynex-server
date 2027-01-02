//go:build e2e

package e2etest

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestThreadHistory(t *testing.T) {
	ctx := t.Context()
	a, ta := env.RegisterUser(t)
	b, tb := env.RegisterUser(t)
	conv := env.MakeFriends(t, ta, tb, a, b)
	get := func(token string, id int64) *sharedv1.MessageEnvelope {
		resp, err := env.Message.GetMessage(ctx, WithAuth(token, &apiv1.GetMessageRequest{ConversationId: conv, MessageId: id}))
		if err != nil {
			return nil
		}
		return resp.Msg.Message
	}
	send := func(token string, client int64, parent *int64, code connect.Code) *apiv1.SendMessageResponse {
		t.Helper()
		result, err := env.Message.SendMessage(ctx, WithAuth(token, &apiv1.SendMessageRequest{
			ConversationId: conv, ClientMessageId: client, ReplyToMessageId: parent,
			Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "context"}}},
		}))
		if code != 0 {
			require.Equal(t, code, connect.CodeOf(err))
			return nil
		}
		require.NoError(t, err)
		require.Eventually(t, func() bool { return get(token, result.Msg.MessageId) != nil }, 5*time.Second, 40*time.Millisecond)
		return result.Msg
	}
	root := send(ta, 11, nil, 0)
	require.Nil(t, root.ThreadRootId)
	r := root.MessageId
	send(ta, 12, proto.Int64(r+1000), connect.CodeNotFound)
	first := send(ta, 12, &r, 0)
	require.Equal(t, r+1, first.MessageId)
	require.Equal(t, r, first.GetThreadRootId())
	send(ta, 13, nil, 0)
	nested := send(ta, 14, &first.MessageId, 0)
	require.Equal(t, r, nested.GetThreadRootId())
	require.True(t, proto.Equal(nested, send(ta, 14, &first.MessageId, 0)))
	last := send(ta, 15, &r, 0)
	for token, want := range map[string]int{ta: 1, tb: 0} {
		res, err := env.Workspace.FindSources(ctx, WithAuth(token, &apiv1.FindSourcesRequest{ConversationId: conv, View: "threads"}))
		require.NoError(t, err)
		require.Len(t, res.Msg.Hits, want)
		if want > 0 {
			require.Equal(t, r, res.Msg.Hits[0].ThreadRootId)
			require.Equal(t, last.MessageId, res.Msg.Hits[0].MessageId)
		}
	}
	fetch := func(token string, q *apiv1.GetThreadHistoryRequest) *apiv1.GetThreadHistoryResponse {
		t.Helper()
		q.ConversationId, q.ThreadRootId = conv, r
		resp, err := env.Message.GetThreadHistory(ctx, WithAuth(token, q))
		require.NoError(t, err)
		return resp.Msg
	}
	page := fetch(tb, &apiv1.GetThreadHistoryRequest{Limit: 2})
	require.Equal(t, r, page.Root.GetMessageId())
	require.True(t, page.HasMore)
	require.Len(t, page.Replies, 2)
	require.Equal(t, last.MessageId, page.Replies[0].MessageId)
	require.Equal(t, first.MessageId, page.Replies[1].ReplyTo.MessageId)
	require.Equal(t, "context", page.Replies[1].ReplyTo.ContentPreview)
	page = fetch(tb, &apiv1.GetThreadHistoryRequest{Cursor: &apiv1.GetThreadHistoryRequest_BeforeMessageId{BeforeMessageId: nested.MessageId}})
	require.Len(t, page.Replies, 1)
	require.False(t, page.HasMore)
	require.Equal(t, first.MessageId, page.Replies[0].MessageId)
	_, err := env.Message.GetThreadHistory(ctx, WithAuth(ta, &apiv1.GetThreadHistoryRequest{ConversationId: conv, ThreadRootId: first.MessageId}))
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	_, err = env.Message.DeleteMessages(ctx, WithAuth(tb, &apiv1.DeleteMessagesRequest{ConversationId: conv, MessageIds: []int64{r, first.MessageId}}))
	require.NoError(t, err)
	send(tb, 21, &first.MessageId, connect.CodeNotFound)
	page = fetch(tb, &apiv1.GetThreadHistoryRequest{Cursor: &apiv1.GetThreadHistoryRequest_AfterMessageId{AfterMessageId: 0}})
	require.Nil(t, page.Root)
	require.Len(t, page.Replies, 2)
	require.Equal(t, nested.MessageId, page.Replies[0].MessageId)
	require.Empty(t, page.Replies[0].ReplyTo.ContentPreview)
	require.Zero(t, page.Replies[0].ReplyTo.SenderId)
	require.Equal(t, "context", get(ta, nested.MessageId).ReplyTo.ContentPreview)
	page = fetch(tb, &apiv1.GetThreadHistoryRequest{Cursor: &apiv1.GetThreadHistoryRequest_AfterMessageId{AfterMessageId: last.MessageId}})
	require.Empty(t, page.Replies)
	_, err = env.Message.RecallMessage(ctx, WithAuth(ta, &apiv1.RecallMessageRequest{ConversationId: conv, MessageId: r}))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return get(ta, r).GetBody().GetRecalled() != nil }, 5*time.Second, 40*time.Millisecond)
	send(ta, 16, &r, connect.CodeFailedPrecondition)
	page = fetch(ta, &apiv1.GetThreadHistoryRequest{})
	require.NotNil(t, page.Root.GetBody().GetRecalled())
	require.Empty(t, page.Replies[0].ReplyTo.ContentPreview)
	_, err = env.Message.DeleteHistory(ctx, WithAuth(tb, &apiv1.DeleteHistoryRequest{ConversationId: conv, UpToMessageId: last.MessageId}))
	require.NoError(t, err)
	_, err = env.Message.GetThreadHistory(ctx, WithAuth(tb, &apiv1.GetThreadHistoryRequest{ConversationId: conv, ThreadRootId: r}))
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
}

// A non-participating member gets ordinary timeline events and a single
// conversation watermark even when replies are grouped by the client.
func TestThreadReadPosition(t *testing.T) {
	ctx := t.Context()
	_, observer, _, _, conv, author, reader, _ := setupGroupWithWS(t)
	send := func(parent *int64) int64 {
		t.Helper()
		res, err := env.Message.SendMessage(ctx, WithAuth(author, &apiv1.SendMessageRequest{
			ConversationId: conv, ClientMessageId: time.Now().UnixNano(), ReplyToMessageId: parent,
			Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "thread"}}},
		}))
		require.NoError(t, err)
		event := observer.WaitForSnUpdate(wsTimeout, func(u *sharedv1.SnUpdate) bool {
			m := u.GetMessageEnvelope()
			return m.GetConversationId() == conv && m.GetMessageId() == res.Msg.MessageId
		})
		if parent != nil {
			m := event.GetMessageEnvelope()
			require.Equal(t, *parent, m.GetReplyTo().GetMessageId())
			require.Equal(t, res.Msg.GetThreadRootId(), m.GetThreadRootId())
			require.Empty(t, m.ReplyTo.ContentPreview)
			if m.GetThreadRootId() == *parent {
				return res.Msg.MessageId
			}
			diff, err := env.Sync.GetDifference(ctx, WithAuth(reader, &apiv1.GetDifferenceRequest{Sn: event.Sn - 1}))
			require.NoError(t, err)
			require.NotEmpty(t, diff.Msg.Updates)
			require.Equal(t, m.GetThreadRootId(), diff.Msg.Updates[0].GetMessageEnvelope().GetThreadRootId())
		}
		return res.Msg.MessageId
	}
	mark := func(id int64) int64 {
		t.Helper()
		_, err := env.Conversation.MarkAsRead(ctx, WithAuth(reader, &apiv1.MarkAsReadRequest{ConversationId: conv, UpToMessageId: id}))
		require.NoError(t, err)
		u := observer.WaitForSnUpdate(wsTimeout, func(u *sharedv1.SnUpdate) bool { return u.GetReadReceipt().GetConversationId() == conv })
		return u.GetReadReceipt().LastReadMessageId
	}
	root := send(nil)
	require.Equal(t, root, mark(root))
	first := send(&root)
	for range 198 {
		send(&root)
	}
	last := send(&first)
	_, err := env.Message.GetThreadHistory(ctx, WithAuth(reader, &apiv1.GetThreadHistoryRequest{ConversationId: conv, ThreadRootId: root}))
	require.NoError(t, err)
	unread := func() int64 {
		res, err := env.Conversation.GetConversation(ctx, WithAuth(reader, &apiv1.GetConversationRequest{ConversationId: conv}))
		require.NoError(t, err)
		c := res.Msg.Conversation
		return c.LastMessageId - c.LastReadMessageId
	}
	require.Equal(t, root+200, last)
	require.Equal(t, int64(200), unread())
	require.Equal(t, last, mark(last))
	require.Equal(t, last, mark(first))
	require.Equal(t, last, mark(last+100))
	require.Zero(t, unread())
	send(&root)
	require.Equal(t, int64(1), unread())
}
