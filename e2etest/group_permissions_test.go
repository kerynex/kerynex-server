//go:build e2e

package e2etest

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/require"
)

// Both devices must lose access even when a stream was started before departure.
func TestGroupLeaveDuringStream(t *testing.T) {
	ctx := t.Context()
	agent := setupTestAgent(t)
	owner := agent.userToken
	phone := RandomPhone()
	uid, reader := env.RegisterUserWithDevice(t, phone, "exit-one")
	reader2 := env.LoginDevice(t, phone, "exit-two")
	c, other := env.RegisterUser(t)
	w1 := ConnectWS(t, env.GatewayWSURL, reader, "exit-one")
	w2 := ConnectWS(t, env.GatewayWSURL, reader2, "exit-two")
	resp, err := env.Group.CreateGroup(ctx, WithAuth(owner, &apiv1.CreateGroupRequest{Name: "Group updates", MemberIds: []int32{uid, c}}))
	require.NoError(t, err)
	gid := resp.Msg.Group.GroupId
	conv := int64(gid)
	invite := func(id int32) {
		_, e := env.Group.InviteMembers(ctx, WithAuth(owner, &apiv1.InviteMembersRequest{GroupId: gid, MemberIds: []int32{id}}))
		require.NoError(t, e)
	}
	invite(agent.agentUserID)
	time.Sleep(time.Second)
	target := prepareFile(t, owner, sharedv1.MediaPurpose_MEDIA_PURPOSE_MESSAGE, "text/plain", 3)
	require.Equal(t, 200, putFile(t, target, []byte("abc")))
	id := finishFile(t, owner, target).FileId
	mid, err := env.Message.SendMessage(ctx, WithAuth(owner, &apiv1.SendMessageRequest{
		ConversationId: conv, ClientMessageId: time.Now().UnixNano(),
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_FILE,
			Content: &sharedv1.MessageBody_File{File: &sharedv1.FileContent{FileId: id, Filename: "private.txt", SizeBytes: 3, MimeType: "text/plain"}}}}))
	require.NoError(t, err)
	get := func(token string) (*connect.Response[apiv1.GetDownloadURLResponse], error) {
		return env.Media.GetDownloadURL(ctx, WithAuth(token, &apiv1.GetDownloadURLRequest{FileId: id}))
	}
	require.Eventually(t, func() bool { _, e := get(reader); return e == nil }, 5*time.Second, 100*time.Millisecond)
	reaction := &apiv1.SetMessageReactionRequest{ConversationId: conv, MessageId: mid.Msg.MessageId, Emoji: "👍"}
	_, err = env.Message.SetMessageReaction(ctx, WithAuth(other, reaction))
	require.NoError(t, err)
	hasReaction := func(token string) bool {
		d, e := env.Sync.GetDifference(ctx, WithAuth(token, &apiv1.GetDifferenceRequest{}))
		if e != nil {
			t.Errorf("get difference failed: %v", e)
			return false
		}
		for _, u := range d.Msg.Updates {
			if u.GetMessageReactionsChanged().GetState().GetConversationId() == conv {
				return true
			}
		}
		return false
	}
	require.Eventually(t, func() bool { return hasReaction(reader) }, 4*time.Second, 100*time.Millisecond)
	client := env.Message
	stream, err := client.SendMessage(ctx, withAgentAuth(agent.token, &apiv1.SendMessageRequest{ConversationId: conv, ClientMessageId: time.Now().UnixNano(),
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_STREAM,
			Content: &sharedv1.MessageBody_Stream{Stream: &sharedv1.StreamContent{Phase: sharedv1.StreamPhase_STREAM_PHASE_START}}}}))
	require.NoError(t, err)
	sid := stream.Msg.MessageId
	match := func(u *apiv1.Update) bool {
		return u.GetSnUpdate().GetMessageEnvelope().GetMessageId() == sid ||
			u.GetNonSnUpdate().GetMessageEnvelope().GetMessageId() == sid
	}
	for _, w := range []*WSClient{w1, w2, agent.ws} {
		w.WaitForUpdate(wsTimeout, match)
		w.DrainUpdates()
	}
	_, err = env.Group.LeaveGroup(ctx, WithAuth(reader, &apiv1.LeaveGroupRequest{GroupId: gid}))
	require.NoError(t, err)
	for _, w := range []*WSClient{w1, w2} {
		w.WaitForSnUpdate(5*time.Second, func(u *sharedv1.SnUpdate) bool { return u.GetRemovedFromGroup().GetGroupId() == gid })
	}
	// Both devices have seen the removal. Only current members may receive the rest.
	_, err = client.PushStreamDelta(ctx, withAgentAuth(agent.token, &apiv1.PushStreamDeltaRequest{ConversationId: conv, MessageId: sid, Seq: 1, Delta: "later"}))
	require.NoError(t, err)
	agent.ws.WaitForUpdate(5*time.Second, match)
	_, err = client.EndStream(ctx, withAgentAuth(agent.token, &apiv1.EndStreamRequest{ConversationId: conv, MessageId: sid, AccumulatedText: "later"}))
	require.NoError(t, err)
	agent.ws.WaitForUpdate(5*time.Second, match)
	for _, w := range []*WSClient{w1, w2} {
		if w.TryWaitForUpdate(time.Second, match) != nil {
			t.Fatal("stream still delivered")
		}
	}
	// Check persisted reactions and fresh authorization on each device.
	for _, token := range []string{reader, reader2} {
		_, e := get(token)
		require.Equal(t, connect.CodeNotFound, connect.CodeOf(e))
		require.False(t, hasReaction(token))
		_, e = env.Message.SetMessageReaction(ctx, WithAuth(token, reaction))
		assertConnectCode(t, e, connect.CodePermissionDenied)
	}
	_, err = get(other)
	require.NoError(t, err)
}

// Concurrent requests for one membership must publish one removal event.
func TestConcurrentGroupExit(t *testing.T) {
	ctx := t.Context()
	_, owner := env.RegisterUser(t)
	phone := RandomPhone()
	uid, first := env.RegisterUserWithDevice(t, phone, "exit-first")
	second := env.LoginDevice(t, phone, "exit-second")
	other, _ := env.RegisterUser(t)
	for _, name := range []string{"two devices", "leave and remove", "two removals"} {
		t.Run(name, func(t *testing.T) {
			r, err := env.Group.CreateGroup(ctx, WithAuth(owner, &apiv1.CreateGroupRequest{Name: "Concurrent exit", MemberIds: []int32{uid, other}}))
			require.NoError(t, err)
			gid := r.Msg.Group.GroupId
			gate := make(chan struct{})
			result := make(chan error, 2)
			for i, token := range []string{first, second} {
				go func() {
					<-gate
					if name == "two removals" || (name == "leave and remove" && i == 1) {
						_, err := env.Group.RemoveMember(ctx, WithAuth(owner, &apiv1.RemoveMemberRequest{GroupId: gid, TargetId: uid}))
						result <- err
						return
					}
					_, err := env.Group.LeaveGroup(ctx, WithAuth(token, &apiv1.LeaveGroupRequest{GroupId: gid}))
					result <- err
				}()
			}
			close(gate)
			accepted := 0
			for range 2 {
				if err := <-result; err == nil {
					accepted++
				} else {
					assertConnectCode(t, err, connect.CodePermissionDenied)
				}
			}
			require.Equal(t, 1, accepted)
			require.Eventually(t, func() bool {
				d, err := env.Sync.GetDifference(ctx, WithAuth(first, &apiv1.GetDifferenceRequest{}))
				if err != nil {
					return false
				}
				events := 0
				for _, u := range d.Msg.Updates {
					if u.GetRemovedFromGroup().GetGroupId() == gid {
						events++
					}
				}
				return events == 1
			}, 5*time.Second, 100*time.Millisecond)
		})
	}
}
