//go:build e2e

package e2etest

import (
	"context"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"connectrpc.com/connect"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ══════════════════════════════════════════════════════════════════
// RPC tests
// ══════════════════════════════════════════════════════════════════

func TestGroup_FullLifecycle(t *testing.T) {
	ctx := context.Background()
	_, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	userIDC, _ := env.RegisterUser(t)

	// Create group with B and C.
	createResp, err := env.Group.CreateGroup(ctx, WithAuth(tokenA, &apiv1.CreateGroupRequest{
		Name: "E2E Group", MemberIds: []int32{userIDB, userIDC},
	}))
	require.NoError(t, err)
	groupID := createResp.Msg.Group.GroupId
	assert.Positive(t, groupID)
	assert.Equal(t, "E2E Group", createResp.Msg.Group.Name)

	// Get group info — returns all members + users.
	infoResp, err := env.Group.GetGroupInfo(ctx, WithAuth(tokenA, &apiv1.GetGroupInfoRequest{GroupId: groupID}))
	require.NoError(t, err)
	assert.Equal(t, "E2E Group", infoResp.Msg.Group.Name)
	assert.Len(t, infoResp.Msg.Members, 3)
	assert.Len(t, infoResp.Msg.Users, 3)

	// Update name.
	_, err = env.Group.UpdateGroupName(ctx, WithAuth(tokenA, &apiv1.UpdateGroupNameRequest{GroupId: groupID, Name: "Renamed"}))
	require.NoError(t, err)

	// Update description.
	_, err = env.Group.UpdateGroupDescription(ctx, WithAuth(tokenA, &apiv1.UpdateGroupDescriptionRequest{GroupId: groupID, Description: "e2e desc"}))
	require.NoError(t, err)

	// List groups.
	listResp, err := env.Group.ListGroups(ctx, WithAuth(tokenA, &apiv1.ListGroupsRequest{}))
	require.NoError(t, err)
	assert.NotEmpty(t, listResp.Msg.Groups)

	// Remove C.
	_, err = env.Group.RemoveMember(ctx, WithAuth(tokenA, &apiv1.RemoveMemberRequest{GroupId: groupID, TargetId: userIDC}))
	require.NoError(t, err)

	// Invite C again.
	_, err = env.Group.InviteMembers(ctx, WithAuth(tokenA, &apiv1.InviteMembersRequest{GroupId: groupID, MemberIds: []int32{userIDC}}))
	require.NoError(t, err)

	// Remove C again for leave test.
	_, err = env.Group.RemoveMember(ctx, WithAuth(tokenA, &apiv1.RemoveMemberRequest{GroupId: groupID, TargetId: userIDC}))
	require.NoError(t, err)

	// B leaves.
	_, err = env.Group.LeaveGroup(ctx, WithAuth(tokenB, &apiv1.LeaveGroupRequest{GroupId: groupID}))
	require.NoError(t, err)

	// A dissolves.
	_, err = env.Group.DissolveGroup(ctx, WithAuth(tokenA, &apiv1.DissolveGroupRequest{GroupId: groupID}))
	require.NoError(t, err)
}

func TestGroup_UpdateAvatar(t *testing.T) {
	ctx := context.Background()
	_, tokenA := env.RegisterUser(t)
	userIDB, _ := env.RegisterUser(t)
	userIDC, _ := env.RegisterUser(t)

	createResp, err := env.Group.CreateGroup(ctx, WithAuth(tokenA, &apiv1.CreateGroupRequest{
		Name: "Avatar Test", MemberIds: []int32{userIDB, userIDC},
	}))
	require.NoError(t, err)
	groupID := createResp.Msg.Group.GroupId

	_, err = env.Group.UpdateGroupAvatar(ctx, WithAuth(tokenA, &apiv1.UpdateGroupAvatarRequest{
		GroupId: groupID, AvatarUrl: "https://example.com/avatar.png",
	}))
	require.NoError(t, err)
}

func TestGroup_AddAndRemoveAgent(t *testing.T) {
	ctx := context.Background()
	_, tokenA := env.RegisterUser(t)
	userIDB, _ := env.RegisterUser(t)
	userIDC, _ := env.RegisterUser(t)

	createResp, err := env.Group.CreateGroup(ctx, WithAuth(tokenA, &apiv1.CreateGroupRequest{
		Name: "Agent Test", MemberIds: []int32{userIDB, userIDC},
	}))
	require.NoError(t, err)
	groupID := createResp.Msg.Group.GroupId

	// Add agent via unified InviteMembers.
	_, err = env.Group.InviteMembers(ctx, WithAuth(tokenA, &apiv1.InviteMembersRequest{
		GroupId: groupID, MemberIds: []int32{agentRootUserID},
	}))
	require.NoError(t, err)

	// Remove agent via unified RemoveMember.
	_, err = env.Group.RemoveMember(ctx, WithAuth(tokenA, &apiv1.RemoveMemberRequest{
		GroupId: groupID, TargetId: agentRootUserID,
	}))
	require.NoError(t, err)
}

// ══════════════════════════════════════════════════════════════════
// WebSocket push tests
// ══════════════════════════════════════════════════════════════════

// setupGroupWithWS creates a group with 3 members (A=owner, B, C),
// connects all to WebSocket, and returns everything needed for push tests.
func setupGroupWithWS(t *testing.T) (wsA, wsB, wsC *WSClient, groupID int32, convID int64, tokenA, tokenB, tokenC string) {
	t.Helper()
	phoneA, phoneB, phoneC := RandomPhone(), RandomPhone(), RandomPhone()

	var userIDB, userIDC int32
	_, tokenA = env.RegisterUserWithDevice(t, phoneA, "ga-dev1")
	userIDB, tokenB = env.RegisterUserWithDevice(t, phoneB, "gb-dev1")
	userIDC, tokenC = env.RegisterUserWithDevice(t, phoneC, "gc-dev1")

	ctx := context.Background()
	createResp, err := env.Group.CreateGroup(ctx, WithAuth(tokenA, &apiv1.CreateGroupRequest{
		Name: "WS Push Group", MemberIds: []int32{userIDB, userIDC},
	}))
	require.NoError(t, err)
	groupID = createResp.Msg.Group.GroupId
	convID = int64(groupID) // GROUP conversation_id = group_id

	// Connect all to WS.
	wsA = ConnectWS(t, env.GatewayWSURL, tokenA, "ga-dev1")
	wsB = ConnectWS(t, env.GatewayWSURL, tokenB, "gb-dev1")
	wsC = ConnectWS(t, env.GatewayWSURL, tokenC, "gc-dev1")

	time.Sleep(500 * time.Millisecond)
	wsA.DrainUpdates()
	wsB.DrainUpdates()
	wsC.DrainUpdates()

	return
}

// TestGroup_WS_CreatePush verifies that all initial members receive
// MemberJoinedEvent (via MessageEnvelope type=GROUP) when a group is created.
func TestGroup_WS_CreatePush(t *testing.T) {
	phoneA, phoneB, phoneC := RandomPhone(), RandomPhone(), RandomPhone()
	_, tokenA := env.RegisterUserWithDevice(t, phoneA, "gc-a1")
	userIDB, _ := env.RegisterUserWithDevice(t, phoneB, "gc-b1")
	userIDC, _ := env.RegisterUserWithDevice(t, phoneC, "gc-c1")

	wsA := ConnectWS(t, env.GatewayWSURL, tokenA, "gc-a1")
	wsB := ConnectWS(t, env.GatewayWSURL, env.LoginDevice(t, phoneB, "gc-b1ws"), "gc-b1ws")
	wsC := ConnectWS(t, env.GatewayWSURL, env.LoginDevice(t, phoneC, "gc-c1ws"), "gc-c1ws")
	time.Sleep(300 * time.Millisecond)
	wsA.DrainUpdates()
	wsB.DrainUpdates()
	wsC.DrainUpdates()

	ctx := context.Background()
	createResp, err := env.Group.CreateGroup(ctx, WithAuth(tokenA, &apiv1.CreateGroupRequest{
		Name: "Create Push", MemberIds: []int32{userIDB, userIDC},
	}))
	require.NoError(t, err)
	convID := int64(createResp.Msg.Group.GroupId)

	// All 3 members should receive a GROUP message with MemberJoinedEvent.
	for _, ws := range []*WSClient{wsA, wsB, wsC} {
		sn := ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			e := sn.GetMessageEnvelope()
			return e != nil && e.ConversationId == convID &&
				e.Body.Type == sharedv1.MessageType_MESSAGE_TYPE_GROUP
		})
		assert.Equal(t, convID, sn.GetMessageEnvelope().ConversationId)
	}
}

// TestGroup_WS_SendMessagePush verifies that all group members receive
// messages sent to the group conversation.
func TestGroup_WS_SendMessagePush(t *testing.T) {
	wsA, wsB, wsC, _, convID, tokenA, _, _ := setupGroupWithWS(t)
	ctx := context.Background()

	sendResp, err := env.Message.SendMessage(ctx, WithAuth(tokenA, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "group hello"}}},
	}))
	require.NoError(t, err)
	msgID := sendResp.Msg.MessageId

	for _, ws := range []*WSClient{wsA, wsB, wsC} {
		sn := ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			e := sn.GetMessageEnvelope()
			return e != nil && e.MessageId == msgID
		})
		assert.Equal(t, "group hello", sn.GetMessageEnvelope().Body.GetText().Text)
	}
}

// TestGroup_WS_InviteMemberPush verifies that all members (including
// the new member) receive MemberJoinedEvent when a member is invited.
func TestGroup_WS_InviteMemberPush(t *testing.T) {
	wsA, wsB, _, groupID, convID, tokenA, _, _ := setupGroupWithWS(t)
	ctx := context.Background()

	// Register a new user D.
	phoneD := RandomPhone()
	userIDD, _ := env.RegisterUserWithDevice(t, phoneD, "gd-dev1")
	wsD := ConnectWS(t, env.GatewayWSURL, env.LoginDevice(t, phoneD, "gd-ws"), "gd-ws")
	time.Sleep(300 * time.Millisecond)
	wsD.DrainUpdates()

	_, err := env.Group.InviteMembers(ctx, WithAuth(tokenA, &apiv1.InviteMembersRequest{
		GroupId: groupID, MemberIds: []int32{userIDD},
	}))
	require.NoError(t, err)

	// All existing members + new member should receive MemberJoinedEvent.
	for _, ws := range []*WSClient{wsA, wsB, wsD} {
		sn := ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			e := sn.GetMessageEnvelope()
			return e != nil && e.ConversationId == convID &&
				e.Body.Type == sharedv1.MessageType_MESSAGE_TYPE_GROUP
		})
		assert.Equal(t, convID, sn.GetMessageEnvelope().ConversationId)
	}
}

// TestGroup_WS_RemoveMemberPush verifies:
// - Remaining members receive MemberRemovedEvent (via GROUP message)
// - Removed member receives RemovedFromGroupEvent (via SnUpdate)
func TestGroup_WS_RemoveMemberPush(t *testing.T) {
	wsA, wsB, wsC, groupID, convID, tokenA, _, _ := setupGroupWithWS(t)
	ctx := context.Background()

	// A removes C.
	_, err := env.Group.RemoveMember(ctx, WithAuth(tokenA, &apiv1.RemoveMemberRequest{
		GroupId: groupID, TargetId: wsC.userID,
	}))
	require.NoError(t, err)

	// A and B should receive MemberRemovedEvent via GROUP message.
	for _, ws := range []*WSClient{wsA, wsB} {
		sn := ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			e := sn.GetMessageEnvelope()
			return e != nil && e.ConversationId == convID &&
				e.Body.Type == sharedv1.MessageType_MESSAGE_TYPE_GROUP
		})
		assert.Equal(t, convID, sn.GetMessageEnvelope().ConversationId)
	}

	// C should receive RemovedFromGroupEvent.
	sn := wsC.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
		return sn.GetRemovedFromGroup() != nil
	})
	assert.Equal(t, groupID, sn.GetRemovedFromGroup().GroupId)
}

// TestGroup_WS_LeaveGroupPush verifies that remaining members receive
// MemberLeftEvent when a member leaves.
func TestGroup_WS_LeaveGroupPush(t *testing.T) {
	wsA, wsB, _, groupID, convID, _, tokenB, _ := setupGroupWithWS(t)
	ctx := context.Background()
	_ = groupID

	// B leaves.
	_, err := env.Group.LeaveGroup(ctx, WithAuth(tokenB, &apiv1.LeaveGroupRequest{GroupId: groupID}))
	require.NoError(t, err)

	// A (and C) should receive MemberLeftEvent via GROUP message.
	sn := wsA.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
		e := sn.GetMessageEnvelope()
		return e != nil && e.ConversationId == convID &&
			e.Body.Type == sharedv1.MessageType_MESSAGE_TYPE_GROUP
	})
	assert.Equal(t, convID, sn.GetMessageEnvelope().ConversationId)
	_ = wsB
}

// TestGroup_WS_DissolveGroupPush verifies that all members receive
// GroupDissolvedEvent when the group is dissolved.
func TestGroup_WS_DissolveGroupPush(t *testing.T) {
	wsA, wsB, wsC, groupID, _, tokenA, _, _ := setupGroupWithWS(t)
	ctx := context.Background()

	_, err := env.Group.DissolveGroup(ctx, WithAuth(tokenA, &apiv1.DissolveGroupRequest{GroupId: groupID}))
	require.NoError(t, err)

	for _, ws := range []*WSClient{wsA, wsB, wsC} {
		ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			return sn.GetGroupDissolved() != nil && sn.GetGroupDissolved().GroupId == groupID
		})
	}
}

// TestGroup_WS_UpdateInfoPush verifies that all members receive
// GroupInfoChangedEvent when group name/description/avatar is updated.
func TestGroup_WS_UpdateInfoPush(t *testing.T) {
	wsA, wsB, wsC, groupID, convID, tokenA, _, _ := setupGroupWithWS(t)
	ctx := context.Background()

	_, err := env.Group.UpdateGroupName(ctx, WithAuth(tokenA, &apiv1.UpdateGroupNameRequest{
		GroupId: groupID, Name: "Updated Name",
	}))
	require.NoError(t, err)

	for _, ws := range []*WSClient{wsA, wsB, wsC} {
		sn := ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			e := sn.GetMessageEnvelope()
			return e != nil && e.ConversationId == convID &&
				e.Body.Type == sharedv1.MessageType_MESSAGE_TYPE_GROUP
		})
		assert.Equal(t, convID, sn.GetMessageEnvelope().ConversationId)
	}
}

// ══════════════════════════════════════════════════════════════════
// Error scenario tests
// ══════════════════════════════════════════════════════════════════

func TestGroup_Error_NotGroupOwner(t *testing.T) {
	ctx := context.Background()
	_, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	userIDC, _ := env.RegisterUser(t)

	createResp, err := env.Group.CreateGroup(ctx, WithAuth(tokenA, &apiv1.CreateGroupRequest{
		Name: "Owner Test", MemberIds: []int32{userIDB, userIDC},
	}))
	require.NoError(t, err)
	groupID := createResp.Msg.Group.GroupId

	// B (non-owner) tries to remove C → should fail with NOT_GROUP_OWNER.
	_, err = env.Group.RemoveMember(ctx, WithAuth(tokenB, &apiv1.RemoveMemberRequest{
		GroupId: groupID, TargetId: userIDC,
	}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodePermissionDenied)
}

func TestGroup_Error_AlreadyMember(t *testing.T) {
	ctx := context.Background()
	_, tokenA := env.RegisterUser(t)
	userIDB, _ := env.RegisterUser(t)
	userIDC, _ := env.RegisterUser(t)

	createResp, err := env.Group.CreateGroup(ctx, WithAuth(tokenA, &apiv1.CreateGroupRequest{
		Name: "Dup Test", MemberIds: []int32{userIDB, userIDC},
	}))
	require.NoError(t, err)
	groupID := createResp.Msg.Group.GroupId

	// Invite B again → should be idempotent (no error, member count unchanged).
	_, err = env.Group.InviteMembers(ctx, WithAuth(tokenA, &apiv1.InviteMembersRequest{
		GroupId: groupID, MemberIds: []int32{userIDB},
	}))
	require.NoError(t, err)

	// Verify member count is still 3.
	infoResp, err := env.Group.GetGroupInfo(ctx, WithAuth(tokenA, &apiv1.GetGroupInfoRequest{GroupId: groupID}))
	require.NoError(t, err)
	assert.Len(t, infoResp.Msg.Members, 3)
}

func TestGroup_Error_OwnerCannotLeave(t *testing.T) {
	ctx := context.Background()
	_, tokenA := env.RegisterUser(t)
	userIDB, _ := env.RegisterUser(t)
	userIDC, _ := env.RegisterUser(t)

	createResp, err := env.Group.CreateGroup(ctx, WithAuth(tokenA, &apiv1.CreateGroupRequest{
		Name: "Leave Test", MemberIds: []int32{userIDB, userIDC},
	}))
	require.NoError(t, err)
	groupID := createResp.Msg.Group.GroupId

	// Owner tries to leave → should fail with OWNER_CANNOT_LEAVE.
	_, err = env.Group.LeaveGroup(ctx, WithAuth(tokenA, &apiv1.LeaveGroupRequest{GroupId: groupID}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodePermissionDenied)
}

func TestGroup_Error_NotGroupMember(t *testing.T) {
	ctx := context.Background()
	_, tokenA := env.RegisterUser(t)
	userIDB, _ := env.RegisterUser(t)
	userIDC, _ := env.RegisterUser(t)
	_, tokenD := env.RegisterUser(t)

	createResp, err := env.Group.CreateGroup(ctx, WithAuth(tokenA, &apiv1.CreateGroupRequest{
		Name: "Non-member Test", MemberIds: []int32{userIDB, userIDC},
	}))
	require.NoError(t, err)
	groupID := createResp.Msg.Group.GroupId

	// D (non-member) tries to get group info → should fail.
	_, err = env.Group.GetGroupInfo(ctx, WithAuth(tokenD, &apiv1.GetGroupInfoRequest{GroupId: groupID}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodePermissionDenied)
}

func TestGroup_Error_DissolvedGroup(t *testing.T) {
	ctx := context.Background()
	_, tokenA := env.RegisterUser(t)
	userIDB, _ := env.RegisterUser(t)
	userIDC, _ := env.RegisterUser(t)

	createResp, err := env.Group.CreateGroup(ctx, WithAuth(tokenA, &apiv1.CreateGroupRequest{
		Name: "Dissolve Test", MemberIds: []int32{userIDB, userIDC},
	}))
	require.NoError(t, err)
	groupID := createResp.Msg.Group.GroupId

	_, err = env.Group.DissolveGroup(ctx, WithAuth(tokenA, &apiv1.DissolveGroupRequest{GroupId: groupID}))
	require.NoError(t, err)

	// Try to send message to dissolved group → should fail.
	convID := int64(groupID)
	_, err = env.Message.SendMessage(ctx, WithAuth(tokenA, &apiv1.SendMessageRequest{
		ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
		Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
			Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "after dissolve"}}},
	}))
	require.Error(t, err)
}

// assertConnectCode is defined in helpers.go.

// ══════════════════════════════════════════════════════════════════
// Group message in conversation — verify group chat messaging works
// ══════════════════════════════════════════════════════════════════

func TestGroup_MessageHistoryAndReadReceipt(t *testing.T) {
	ctx := context.Background()
	_, _, _, _, convID, tokenA, tokenB, _ := setupGroupWithWS(t)

	// A sends 3 messages.
	var lastMsgID int64
	for i := range 3 {
		resp, err := env.Message.SendMessage(ctx, WithAuth(tokenA, &apiv1.SendMessageRequest{
			ConversationId: convID, ClientMessageId: rand.Int64N(999999999) + 1, //nolint:gosec
			Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
				Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: fmt.Sprintf("group msg %d", i)}}},
		}))
		require.NoError(t, err)
		lastMsgID = resp.Msg.MessageId
	}
	time.Sleep(1 * time.Second)

	// B reads message history.
	histResp, err := env.Message.GetMessageHistory(ctx, WithAuth(tokenB, &apiv1.GetMessageHistoryRequest{
		ConversationId: convID, Limit: 50,
	}))
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(histResp.Msg.Messages), 3)

	// B marks as read.
	_, err = env.Conversation.MarkAsRead(ctx, WithAuth(tokenB, &apiv1.MarkAsReadRequest{
		ConversationId: convID, UpToMessageId: lastMsgID,
	}))
	require.NoError(t, err)
}

// A conversation row can outlive membership. It must never grant group access.
func TestGroupFormerMember(t *testing.T) {
	for _, action := range []string{"leave", "remove"} {
		t.Run(action, func(t *testing.T) {
			ctx := context.Background()
			_, former, current, groupID, convID, ownerToken, formerToken, _ := setupGroupWithWS(t)
			before, err := env.Conversation.GetConversation(ctx, WithAuth(formerToken, &apiv1.GetConversationRequest{ConversationId: convID}))
			require.NoError(t, err)
			require.NotNil(t, before.Msg)
			if action == "leave" {
				_, err = env.Group.LeaveGroup(ctx, WithAuth(formerToken, &apiv1.LeaveGroupRequest{GroupId: groupID}))
			} else {
				_, err = env.Group.RemoveMember(ctx, WithAuth(ownerToken, &apiv1.RemoveMemberRequest{GroupId: groupID, TargetId: former.userID}))
			}
			require.NoError(t, err)
			send := func(token string) (*connect.Response[apiv1.SendMessageResponse], error) {
				return env.Message.SendMessage(ctx, WithAuth(token, &apiv1.SendMessageRequest{
					ConversationId: convID, ClientMessageId: time.Now().UnixNano() / 1000,
					Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "members only"}}},
				}))
			}
			sent, err := send(ownerToken)
			require.NoError(t, err)
			match := func(update *sharedv1.SnUpdate) bool {
				msg := update.GetMessageEnvelope()
				return msg.GetConversationId() == convID && msg.GetMessageId() == sent.Msg.MessageId
			}
			current.WaitForSnUpdate(wsTimeout, match)
			leaked := former.TryWaitForSnUpdate(time.Second, match) != nil
			assert.False(t, leaked, "former member received new group message")
			diff, err := env.Sync.GetDifference(ctx, WithAuth(formerToken, &apiv1.GetDifferenceRequest{}))
			require.NoError(t, err)
			require.NotEmpty(t, diff.Msg.Updates)
			var last int32
			for _, u := range diff.Msg.Updates {
				assert.NotEqual(t, convID, u.GetMessageEnvelope().GetConversationId(), "stale group content replayed")
				assert.Equal(t, last+1, u.Sn)
				last = u.Sn
			}
			assert.Equal(t, last, diff.Msg.Sn)
			_, err = env.Message.GetMessageHistory(ctx, WithAuth(formerToken, &apiv1.GetMessageHistoryRequest{ConversationId: convID, Limit: 20}))
			assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err), "history")
			_, err = env.Message.GetThreadHistory(ctx, WithAuth(formerToken, &apiv1.GetThreadHistoryRequest{ConversationId: convID, ThreadRootId: sent.Msg.MessageId}))
			assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err), "thread history")
			_, err = env.Conversation.GetConversation(ctx, WithAuth(formerToken, &apiv1.GetConversationRequest{ConversationId: convID}))
			assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err), "conversation")
			list, err := env.Conversation.ListConversations(ctx, WithAuth(formerToken, &apiv1.ListConversationsRequest{}))
			require.NoError(t, err)
			assert.Empty(t, list.Msg.Conversations, "former member still sees the group")
			_, err = send(formerToken)
			assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err), "send")
		})
	}
}

// TestGroupSenderDedup exercises two independent client counters and concurrent
// retries of each message. An uninvolved member verifies persisted history.
func TestGroupSenderDedup(t *testing.T) {
	_, _, _, _, convID, a, b, c := setupGroupWithWS(t)
	ctx := t.Context()
	type receipt struct {
		sender      int
		id, created int64
		err         error
	}
	const attempts = 4
	responses := make(chan receipt, 2*attempts)
	start := make(chan struct{})
	for sender, token := range []string{a, b} {
		for range attempts {
			go func() {
				<-start
				resp, err := env.Message.SendMessage(ctx, WithAuth(token, &apiv1.SendMessageRequest{
					ClientMessageId: 1, ConversationId: convID,
					Body: &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT,
						Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: fmt.Sprintf("sender %d", sender)}}},
				}))
				result := receipt{sender: sender, err: err}
				if err == nil {
					result.id, result.created = resp.Msg.MessageId, resp.Msg.CreatedAt
				}
				responses <- result
			}()
		}
	}
	close(start)
	var saved [2]receipt
	for range 2 * attempts {
		got := <-responses
		require.NoError(t, got.err)
		require.Positive(t, got.id)
		require.Positive(t, got.created)
		if saved[got.sender].id == 0 {
			saved[got.sender] = got
		}
		require.Equal(t, saved[got.sender], got)
	}
	require.NotEqual(t, saved[0].id, saved[1].id)
	require.Eventually(t, func() bool {
		history, err := env.Message.GetMessageHistory(ctx, WithAuth(c, &apiv1.GetMessageHistoryRequest{ConversationId: convID, Limit: 20}))
		if err != nil {
			return false
		}
		var counts [2]int
		for _, msg := range history.Msg.Messages {
			if msg.ClientMessageId != 1 {
				continue
			}
			for i, r := range saved {
				if msg.MessageId == r.id && msg.CreatedAt == r.created && msg.Body.GetText().GetText() == fmt.Sprintf("sender %d", i) {
					counts[i]++
				}
			}
		}
		return counts == [2]int{1, 1}
	}, 10*time.Second, 100*time.Millisecond)
}
