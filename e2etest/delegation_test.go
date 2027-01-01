//go:build e2e

package e2etest

import (
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect"
	api "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	shared "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/require"
)

// TestAgentAttachmentScope exercises both the message and storage boundaries.
func TestAgentAttachmentScope(t *testing.T) {
	ctx := t.Context()
	uid, owner := env.RegisterUser(t)
	agent, err := env.Agent.CreateAgent(ctx, WithAuth(owner, &api.CreateAgentRequest{
		Username: fmt.Sprintf("scope_%d", uid), Name: "Source checker", Signature: "Test",
	}))
	require.NoError(t, err)
	aid, token := agent.Msg.Profile.User.UserId, agent.Msg.Token
	mode := shared.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBSOCKET
	_, err = env.Agent.SetAgentConfig(ctx, WithAuth(owner, &api.SetAgentConfigRequest{AgentUserId: aid, DeliveryMode: &mode}))
	require.NoError(t, err)
	first, _ := env.RegisterUser(t)
	second, _ := env.RegisterUser(t)
	group, err := env.Group.CreateGroup(ctx, WithAuth(owner, &api.CreateGroupRequest{Name: "Source test", MemberIds: []int32{first, second}}))
	require.NoError(t, err)
	gid := group.Msg.Group.GroupId
	conv := int64(gid)
	invite := func() {
		t.Helper()
		_, e := env.Group.InviteMembers(ctx, WithAuth(owner, &api.InviteMembersRequest{GroupId: gid, MemberIds: []int32{aid}}))
		require.NoError(t, e)
	}
	invite()
	type source struct {
		id   int64
		file string
	}
	upload := func(name string, client int64) source {
		t.Helper()
		data := []byte(name + " content")
		target := prepareFile(t, owner, shared.MediaPurpose_MEDIA_PURPOSE_MESSAGE, "text/plain", len(data))
		require.Equal(t, 200, putFile(t, target, data))
		file := finishFile(t, owner, target).FileId
		sent, e := env.Message.SendMessage(ctx, WithAuth(owner, &api.SendMessageRequest{
			ConversationId: conv, ClientMessageId: client,
			Body: &shared.MessageBody{Type: shared.MessageType_MESSAGE_TYPE_FILE, Content: &shared.MessageBody_File{
				File: &shared.FileContent{FileId: file, Filename: name, SizeBytes: int64(len(data)), MimeType: "text/plain"},
			}},
		}))
		require.NoError(t, e)
		id := sent.Msg.MessageId
		require.Eventually(t, func() bool {
			_, e := env.Message.GetMessage(ctx, WithAuth(owner, &api.GetMessageRequest{ConversationId: conv, MessageId: id}))
			return e == nil
		}, 5*time.Second, 50*time.Millisecond)
		return source{id, file}
	}
	private := upload("private.txt", 71)
	selected := upload("selected.txt", 72)
	check := func(item source, allowed bool) {
		t.Helper()
		_, readErr := env.Message.GetMessage(ctx, WithAuth(token, &api.GetMessageRequest{ConversationId: conv, MessageId: item.id}))
		link, signErr := env.Media.GetDownloadURL(ctx, WithAuth(token, &api.GetDownloadURLRequest{FileId: item.file}))
		if allowed {
			require.NoError(t, readErr)
			require.NoError(t, signErr)
			require.NotEmpty(t, link.Msg.Url)
			return
		}
		for _, e := range []error{readErr, signErr} {
			require.Error(t, e)
			require.Contains(t, []connect.Code{connect.CodePermissionDenied, connect.CodeNotFound}, connect.CodeOf(e))
		}
	}
	share := func() int64 {
		t.Helper()
		res, e := env.Safety.GrantAgentAccess(ctx, WithAuth(owner, &api.GrantAgentAccessRequest{
			ConversationId: conv, MessageId: selected.id, AgentId: aid, IncludeAttachment: true, TtlSeconds: 3600,
		}))
		require.NoError(t, e)
		check(selected, true)
		check(private, false)
		return res.Msg.Grant.GrantId
	}
	check(private, false)
	check(selected, false)
	grant := share()
	_, err = env.Safety.RevokeAgentAccess(ctx, WithAuth(owner, &api.RevokeAgentAccessRequest{GrantId: grant}))
	require.NoError(t, err)
	check(selected, false)
	share()
	_, err = env.Group.RemoveMember(ctx, WithAuth(owner, &api.RemoveMemberRequest{GroupId: gid, TargetId: aid}))
	require.NoError(t, err)
	check(selected, false)
	invite()
	check(selected, false)
	check(private, false)
	grants, err := env.Safety.ListAgentGrants(ctx, WithAuth(owner, &api.ListAgentGrantsRequest{}))
	require.NoError(t, err)
	require.Empty(t, grants.Msg.Grants)
}
