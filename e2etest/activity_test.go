//go:build e2e

package e2etest

import (
	"testing"
	"time"

	api "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	shared "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func activitySend(t *testing.T, token string, conv, client int64) int64 {
	t.Helper()
	s, err := env.Message.SendMessage(t.Context(), WithAuth(token, &api.SendMessageRequest{ConversationId: conv, ClientMessageId: client, Body: &shared.MessageBody{Type: shared.MessageType_MESSAGE_TYPE_TEXT, Content: &shared.MessageBody_Text{Text: &shared.TextContent{Text: "activity"}}}}))
	require.NoError(t, err)
	id := s.Msg.MessageId
	require.Eventually(t, func() bool {
		c, err := env.Conversation.GetConversation(t.Context(), WithAuth(token, &api.GetConversationRequest{ConversationId: conv}))
		return err == nil && c.Msg.Conversation.LastMessageId >= id
	}, 5*time.Second, 60*time.Millisecond)
	return id
}

func TestActivity(t *testing.T) {
	a, a2, b, conv, ta, tb := setupThreeDevices(t)
	ctx := t.Context()
	first := activitySend(t, tb, conv, 401)
	second := activitySend(t, tb, conv, 402)
	set := func(token string, seq int64, on bool) {
		_, err := env.Activity.SetTyping(ctx, WithAuth(token, &api.SetTypingRequest{ConversationId: conv, ThreadRootId: first, Sequence: seq, Active: on}))
		require.NoError(t, err)
	}
	next := func() *shared.TypingEvent {
		v := b.WaitForUpdate(wsTimeout, func(u *api.Update) bool { return u.GetNonSnUpdate().GetTyping() != nil })
		return v.GetNonSnUpdate().GetTyping()
	}
	set(ta, 1, true)
	e := next()
	require.Equal(t, first, e.ThreadRootId)
	require.Positive(t, e.ExpiresAt)
	set(a2.token, 1, true)
	require.Greater(t, next().Revision, e.Revision)
	set(ta, 2, false)
	require.Positive(t, next().ExpiresAt)
	set(ta, 1, true)
	set(a2.token, 2, false)
	require.Zero(t, next().ExpiresAt)
	get := func(token string) *api.GetReceiptsResponse {
		res, err := env.Activity.GetReceipts(ctx, WithAuth(token, &api.GetReceiptsRequest{ConversationId: conv, MessageIds: []int64{first, second}, ListForId: second}))
		require.NoError(t, err)
		return res.Msg
	}
	require.Empty(t, get(ta).Receipts)
	require.Len(t, get(tb).Receipts, 2)
	_, err := env.Conversation.MarkAsRead(ctx, WithAuth(a.token, &api.MarkAsReadRequest{ConversationId: conv, UpToMessageId: second}))
	require.NoError(t, err)
	confirm := func(token string, read int64, ids ...int64) {
		_, err := env.Activity.ConfirmActivity(ctx, WithAuth(token, &api.ConfirmActivityRequest{ConversationId: conv, ReadThrough: read, DeliveredIds: ids}))
		require.NoError(t, err)
	}
	_, err = env.Activity.ConfirmActivity(ctx, WithAuth(ta, &api.ConfirmActivityRequest{ConversationId: conv, ReadThrough: second + 100}))
	require.Error(t, err)
	confirm(ta, 0, second)
	b.WaitForUpdate(wsTimeout, func(u *api.Update) bool { return u.GetNonSnUpdate().GetReceiptsChanged() != nil })
	view := get(tb)
	require.False(t, view.Receipts[0].Delivered)
	require.True(t, view.Receipts[1].Delivered)
	require.Zero(t, view.Receipts[1].ReadCount)
	confirm(ta, second)
	confirm(a2.token, first, second)
	view = get(tb)
	require.EqualValues(t, 1, view.Receipts[1].ReadCount)
	require.Len(t, view.Readers, 1)
	require.Equal(t, second, view.PrivateReadThrough)
	for _, enabled := range []bool{false, true} {
		_, err = env.Activity.ActivitySettings(ctx, WithAuth(ta, &api.ActivitySettingsRequest{ShareRead: proto.Bool(enabled), ShareTyping: proto.Bool(enabled)}))
		require.NoError(t, err)
		if !enabled {
			confirm(a2.token, second)
		}
		require.Empty(t, get(tb).Readers)
		require.Zero(t, get(tb).PrivateReadThrough)
	}
	_, err = env.Contact.BlockUser(ctx, WithAuth(ta, &api.BlockUserRequest{TargetUserId: b.userID}))
	require.NoError(t, err)
	_, err = env.Activity.GetReceipts(ctx, WithAuth(tb, &api.GetReceiptsRequest{ConversationId: conv, MessageIds: []int64{first}}))
	require.Error(t, err)
	_, err = env.Activity.SetTyping(ctx, WithAuth(tb, &api.SetTypingRequest{ConversationId: conv, Active: true, Sequence: 3}))
	require.Error(t, err)
}

func TestGroupActivity(t *testing.T) {
	_, a := env.RegisterUser(t)
	bid, b := env.RegisterUser(t)
	cid, c := env.RegisterUser(t)
	ctx := t.Context()
	g, err := env.Group.CreateGroup(ctx, WithAuth(a, &api.CreateGroupRequest{Name: "readers", MemberIds: []int32{bid, cid}}))
	require.NoError(t, err)
	conv := int64(g.Msg.Group.GroupId)
	mid := activitySend(t, a, conv, 701)
	for _, token := range []string{b, c, c} {
		_, err = env.Activity.ConfirmActivity(ctx, WithAuth(token, &api.ConfirmActivityRequest{ConversationId: conv, ReadThrough: mid}))
		require.NoError(t, err)
	}
	check := func(count int) {
		v, err := env.Activity.GetReceipts(ctx, WithAuth(a, &api.GetReceiptsRequest{ConversationId: conv, MessageIds: []int64{mid}, ListForId: mid}))
		require.NoError(t, err)
		require.Len(t, v.Msg.Readers, count)
		require.EqualValues(t, count, v.Msg.Receipts[0].ReadCount)
	}
	check(2)
	_, err = env.Group.RemoveMember(ctx, WithAuth(a, &api.RemoveMemberRequest{GroupId: g.Msg.Group.GroupId, TargetId: cid}))
	require.NoError(t, err)
	check(1)
	_, err = env.Activity.SetTyping(ctx, WithAuth(c, &api.SetTypingRequest{ConversationId: conv, Active: true, Sequence: 1}))
	require.Error(t, err)
	_, err = env.Group.InviteMembers(ctx, WithAuth(a, &api.InviteMembersRequest{GroupId: g.Msg.Group.GroupId, MemberIds: []int32{cid}}))
	require.NoError(t, err)
	check(1)
	_, err = env.Message.DeleteHistory(ctx, WithAuth(b, &api.DeleteHistoryRequest{ConversationId: conv, UpToMessageId: mid}))
	require.NoError(t, err)
	check(0)
}

func TestActivityPrivacy(t *testing.T) {
	ctx := t.Context()
	agent := setupTestAgent(t)
	_, err := env.Activity.ActivitySettings(ctx, WithAuth(agent.token, &api.ActivitySettingsRequest{}))
	require.Error(t, err)
	_, err = env.Activity.ConfirmActivity(ctx, WithAuth(agent.token, &api.ConfirmActivityRequest{ConversationId: agent.convID, ReadThrough: 1}))
	require.Error(t, err)
	_, err = env.Activity.SetTyping(ctx, WithAuth(agent.userToken, &api.SetTypingRequest{ConversationId: agent.convID, Active: true, Sequence: 1}))
	require.Error(t, err)

	aid, a := env.RegisterUser(t)
	bid, b := env.RegisterUser(t)
	conv := env.MakeFriends(t, a, b, aid, bid)
	mid := activitySend(t, a, conv, 811)
	get := func() (*api.GetReceiptsResponse, error) {
		page, err := env.Activity.GetReceipts(ctx, WithAuth(a, &api.GetReceiptsRequest{ConversationId: conv, MessageIds: []int64{mid}, ListForId: mid}))
		if err != nil {
			return nil, err
		}
		return page.Msg, nil
	}
	_, err = env.Conversation.MarkAsRead(ctx, WithAuth(b, &api.MarkAsReadRequest{ConversationId: conv, UpToMessageId: mid}))
	require.NoError(t, err)
	page, err := get()
	require.NoError(t, err)
	require.False(t, page.Receipts[0].Delivered)
	require.Zero(t, page.PrivateReadThrough)
	_, err = env.Activity.ConfirmActivity(ctx, WithAuth(b, &api.ConfirmActivityRequest{ConversationId: conv, DeliveredIds: []int64{mid}, ReadThrough: mid}))
	require.NoError(t, err)
	page, err = get()
	require.NoError(t, err)
	require.True(t, page.Receipts[0].Delivered)
	require.Equal(t, mid, page.PrivateReadThrough)
	challenge, err := env.Safety.RequestAccountDeletion(ctx, WithAuth(b, &api.RequestAccountDeletionRequest{}))
	require.NoError(t, err)
	_, err = env.Safety.DeleteAccount(ctx, WithAuth(b, &api.DeleteAccountRequest{Challenge: challenge.Msg.Challenge, Confirm: true, Code: testVerifyCode}))
	require.NoError(t, err)
	_, err = get()
	require.Error(t, err)
}
