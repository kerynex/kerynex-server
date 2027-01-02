//go:build e2e

package e2etest

import (
	"testing"
	"time"

	"github.com/google/uuid"
	api "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestChatWorkflows(t *testing.T) {
	ctx := t.Context()
	owner, a := env.RegisterUser(t)
	member, b := env.RegisterUser(t)
	third, c := env.RegisterUser(t)
	_, outsider := env.RegisterUser(t)
	dm := env.MakeFriends(t, a, b, owner, member)
	g, e := env.Group.CreateGroup(ctx, WithAuth(a, &api.CreateGroupRequest{Name: "Focus", MemberIds: []int32{member, third}}))
	require.NoError(t, e)
	gid := g.Msg.Group.GroupId
	group := int64(gid)
	admin := &api.SetGroupAdminRequest{GroupId: gid, UserId: member, Admin: true}
	_, e = env.Group.SetGroupAdmin(ctx, WithAuth(b, admin))
	require.Error(t, e)
	_, e = env.Group.SetGroupAdmin(ctx, WithAuth(a, admin))
	require.NoError(t, e)
	invite := &api.GroupInviteRequest{GroupId: gid}
	_, e = env.Group.GroupInvite(ctx, WithAuth(c, invite))
	require.Error(t, e)
	issued, e := env.Group.GroupInvite(ctx, WithAuth(b, invite))
	require.NoError(t, e)
	join := &api.JoinByInviteRequest{Token: issued.Msg.Token}
	_, e = env.Group.JoinByInvite(ctx, WithAuth(outsider, join))
	require.NoError(t, e)
	_, e = env.Group.JoinByInvite(ctx, WithAuth(outsider, join))
	require.Error(t, e)
	_, e = env.Group.GroupInvite(ctx, WithAuth(a, &api.GroupInviteRequest{GroupId: gid, Revoke: true}))
	require.NoError(t, e)
	mid := activitySend(t, a, group, 51)
	require.Eventually(t, func() bool {
		_, err := env.Message.GetMessage(ctx, WithAuth(a, &api.GetMessageRequest{ConversationId: group, MessageId: mid}))
		return err == nil
	}, 5*time.Second, 50*time.Millisecond)
	follow := &api.ChangeFollowUpRequest{ConversationId: group, MessageId: mid, Action: "create", DueAt: 1, RequestId: uuid.NewString()}
	created, e := env.Workspace.ChangeFollowUp(ctx, WithAuth(b, follow))
	require.NoError(t, e)
	require.Positive(t, created.Msg.Version)
	repeated, e := env.Workspace.ChangeFollowUp(ctx, WithAuth(b, follow))
	require.NoError(t, e)
	require.Equal(t, created.Msg.Version, repeated.Msg.Version)
	follow.DueAt++
	mismatch, e := env.Workspace.ChangeFollowUp(ctx, WithAuth(b, follow))
	require.NoError(t, e)
	require.True(t, mismatch.Msg.Conflict)
	require.Zero(t, mismatch.Msg.Version)
	follow.DueAt--
	follow.RequestId = uuid.NewString()
	followConflict, e := env.Workspace.ChangeFollowUp(ctx, WithAuth(b, follow))
	require.NoError(t, e)
	require.True(t, followConflict.Msg.Conflict)
	followList := func(who, view string) int {
		page, err := env.Workspace.ListFollowUps(ctx, WithAuth(who, &api.ListFollowUpsRequest{View: view}))
		require.NoError(t, err)
		return len(page.Msg.Items)
	}
	require.Equal(t, 0, followList(c, ""))
	require.Equal(t, 1, followList(b, "due"))
	require.Eventually(t, func() bool { return followList(b, "inbox") == 1 }, 15*time.Second, 500*time.Millisecond)
	updateFollow := func(action string, due int64) {
		follow.Action, follow.DueAt, follow.RequestId = action, due, uuid.NewString()
		next, err := env.Workspace.ChangeFollowUp(ctx, WithAuth(b, follow))
		require.NoError(t, err)
		require.False(t, next.Msg.Conflict)
		follow.Version = next.Msg.Version
	}
	follow.Version = created.Msg.Version
	updateFollow("reschedule", time.Now().Add(time.Hour).UnixMilli())
	require.Zero(t, followList(b, "inbox"))
	updateFollow("complete", 0)
	require.Equal(t, 1, followList(b, "completed"))
	updateFollow("reopen", 0)
	require.Equal(t, 1, followList(b, "open"))
	updateFollow("delete", 0)
	require.Zero(t, followList(b, ""))
	follow.Version = 0
	updateFollow("create", 0)
	mark := &api.SetMessageMarkRequest{ConversationId: group, MessageId: mid, Kind: "saved", Enabled: true}
	for range 2 {
		_, e = env.Workspace.SetMessageMark(ctx, WithAuth(b, mark))
		require.NoError(t, e)
	}
	find := func(who string, expected int) {
		hits, err := env.Workspace.FindSources(ctx, WithAuth(who, &api.FindSourcesRequest{View: "saved", ConversationId: group}))
		require.NoError(t, err)
		require.Len(t, hits.Msg.Hits, expected)
	}
	checkWindow := func(from, until, before int64, count int) {
		hits, err := env.Workspace.FindSources(ctx, WithAuth(b, &api.FindSourcesRequest{ConversationId: group, SenderId: owner, Query: "activity", FromAt: from, UntilAt: until, BeforeId: before}))
		require.NoError(t, err)
		require.Len(t, hits.Msg.Hits, count)
	}
	original, e := env.Message.GetMessage(ctx, WithAuth(b, &api.GetMessageRequest{ConversationId: group, MessageId: mid}))
	require.NoError(t, e)
	at := original.Msg.Message.CreatedAt
	checkWindow(at, at+1, 0, 1)
	checkWindow(0, at, 0, 0)
	checkWindow(0, 0, mid, 0)
	find(a, 0)
	find(b, 1)
	second := activitySend(t, a, group, 52)
	f := &api.ForwardMessagesRequest{ConversationId: group, DestinationId: dm, BatchId: 100, MessageIds: []int64{second, mid}}
	first, e := env.Workspace.ForwardMessages(ctx, WithAuth(b, f))
	require.NoError(t, e)
	again, e := env.Workspace.ForwardMessages(ctx, WithAuth(b, f))
	require.NoError(t, e)
	require.Equal(t, first.Msg.MessageIds, again.Msg.MessageIds)
	require.Len(t, first.Msg.MessageIds, 2)
	require.Less(t, first.Msg.MessageIds[0], first.Msg.MessageIds[1])
	f.BatchId, f.Merge = 200, true
	merged, e := env.Workspace.ForwardMessages(ctx, WithAuth(b, f))
	require.NoError(t, e)
	require.Len(t, merged.Msg.MessageIds, 1)
	_, e = env.Workspace.SetMessageMark(ctx, WithAuth(b, &api.SetMessageMarkRequest{ConversationId: group, MessageId: mid, Kind: "saved", Enabled: false}))
	require.NoError(t, e)
	find(b, 0)
	_, e = env.Workspace.SetMessageMark(ctx, WithAuth(b, mark))
	require.NoError(t, e)
	draft := &api.ChatStateRequest{ConversationId: group, Draft: proto.String("work"), AnchorId: mid}
	v, e := env.Workspace.ChatState(ctx, WithAuth(b, draft))
	require.NoError(t, e)
	require.EqualValues(t, 1, v.Msg.Version)
	draft.Draft = proto.String("")
	conflict, e := env.Workspace.ChatState(ctx, WithAuth(b, draft))
	require.NoError(t, e)
	require.True(t, conflict.Msg.Conflict)
	draft.Version = 1
	cleared, e := env.Workspace.ChatState(ctx, WithAuth(b, draft))
	require.NoError(t, e)
	require.Empty(t, cleared.Msg.Draft)
	peer := func(token string, want bool) {
		p, err := env.Workspace.GetPresence(ctx, WithAuth(token, &api.GetPresenceRequest{UserId: member}))
		require.NoError(t, err)
		require.Equal(t, want, p.Msg.Visible)
	}
	peer(a, false)
	_, e = env.Workspace.InboxSettings(ctx, WithAuth(b, &api.InboxSettingsRequest{SharePresence: proto.Bool(true), Keywords: proto.String("deploy")}))
	require.NoError(t, e)
	peer(a, true)
	peer(c, false)
	_, e = env.Workspace.InboxSettings(ctx, WithAuth(b, &api.InboxSettingsRequest{SharePresence: proto.Bool(false)}))
	require.NoError(t, e)
	peer(a, false)
	issued, e = env.Group.GroupInvite(ctx, WithAuth(b, invite))
	require.NoError(t, e)
	join.Token = issued.Msg.Token
	_, e = env.Group.LeaveGroup(ctx, WithAuth(b, &api.LeaveGroupRequest{GroupId: gid}))
	require.NoError(t, e)
	find(b, 0)
	require.Zero(t, followList(b, ""))
	_, e = env.Group.JoinByInvite(ctx, WithAuth(b, join))
	require.Error(t, e)
	_, e = env.Workspace.ChatState(ctx, WithAuth(b, draft))
	require.Error(t, e)
	_, e = env.Workspace.ForwardMessages(ctx, WithAuth(b, f))
	require.Error(t, e)
}
