//go:build e2e

package e2etest

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── RPC tests ──

func TestContact_FriendRequestFlow(t *testing.T) {
	ctx := context.Background()
	_, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)

	frResp, err := env.Contact.SendFriendRequest(ctx, WithAuth(tokenA, &apiv1.SendFriendRequestRequest{
		TargetUserId: userIDB, Message: "hello",
	}))
	require.NoError(t, err)
	assert.Positive(t, frResp.Msg.RequestId)

	pendingResp, err := env.Contact.ListPendingRequests(ctx, WithAuth(tokenB, &apiv1.ListPendingRequestsRequest{}))
	require.NoError(t, err)
	assert.NotEmpty(t, pendingResp.Msg.Items)

	_, err = env.Contact.AcceptFriendRequest(ctx, WithAuth(tokenB, &apiv1.AcceptFriendRequestRequest{
		RequestId: frResp.Msg.RequestId,
	}))
	require.NoError(t, err)

	contactsResp, err := env.Contact.ListContacts(ctx, WithAuth(tokenA, &apiv1.ListContactsRequest{}))
	require.NoError(t, err)
	assert.NotEmpty(t, contactsResp.Msg.Contacts)
}

func TestContact_RejectFriendRequest(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)
	_, tokenC := env.RegisterUser(t)

	frResp, err := env.Contact.SendFriendRequest(ctx, WithAuth(tokenC, &apiv1.SendFriendRequestRequest{
		TargetUserId: userIDA, Message: "reject me",
	}))
	require.NoError(t, err)

	_, err = env.Contact.RejectFriendRequest(ctx, WithAuth(tokenA, &apiv1.RejectFriendRequestRequest{
		RequestId: frResp.Msg.RequestId,
	}))
	require.NoError(t, err)
}

func TestContact_UpdateAlias(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	env.MakeFriends(t, tokenA, tokenB, userIDA, userIDB)

	alias := "buddy"
	_, err := env.Contact.UpdateContactAlias(ctx, WithAuth(tokenA, &apiv1.UpdateContactAliasRequest{
		ContactUserId: userIDB, Alias: &alias,
	}))
	require.NoError(t, err)
}

func TestContact_SearchUsers(t *testing.T) {
	ctx := context.Background()
	_, tokenA := env.RegisterUser(t)

	resp, err := env.Contact.SearchUsers(ctx, WithAuth(tokenA, &apiv1.SearchUsersRequest{
		Query: RandomPhone(),
	}))
	require.NoError(t, err)
	_ = resp
}

func TestContact_BlockFlow(t *testing.T) {
	ctx := context.Background()
	_, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)

	userIDA := int32(0)
	env.MakeFriends(t, tokenA, tokenB, userIDA, userIDB)

	_, err := env.Contact.BlockUser(ctx, WithAuth(tokenA, &apiv1.BlockUserRequest{TargetUserId: userIDB}))
	require.NoError(t, err)

	blockedResp, err := env.Contact.ListBlocked(ctx, WithAuth(tokenA, &apiv1.ListBlockedRequest{}))
	require.NoError(t, err)
	assert.NotEmpty(t, blockedResp.Msg.Blocked)

	_, err = env.Contact.UnblockUser(ctx, WithAuth(tokenA, &apiv1.UnblockUserRequest{TargetUserId: userIDB}))
	require.NoError(t, err)
}

// ── WebSocket push tests ──

func TestContact_WS_FriendRequestAcceptPush(t *testing.T) {
	phoneA := RandomPhone()
	phoneB := RandomPhone()

	userIDA, tokenA1 := env.RegisterUserWithDevice(t, phoneA, "a-dev1")
	tokenA2 := env.LoginDevice(t, phoneA, "a-dev2")
	userIDB, tokenB1 := env.RegisterUserWithDevice(t, phoneB, "b-dev1")
	_ = userIDA

	wsA1 := ConnectWS(t, env.GatewayWSURL, tokenA1, "a-dev1")
	wsA2 := ConnectWS(t, env.GatewayWSURL, tokenA2, "a-dev2")
	wsB1 := ConnectWS(t, env.GatewayWSURL, tokenB1, "b-dev1")
	time.Sleep(300 * time.Millisecond)
	wsA1.DrainUpdates()
	wsA2.DrainUpdates()
	wsB1.DrainUpdates()

	ctx := context.Background()
	frResp, err := env.Contact.SendFriendRequest(ctx, WithAuth(tokenA1, &apiv1.SendFriendRequestRequest{
		TargetUserId: userIDB, Message: "ws-test",
	}))
	require.NoError(t, err)
	reqID := frResp.Msg.RequestId

	// B receives FriendRequestReceived.
	snB := wsB1.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
		return sn.GetFriendRequestReceived() != nil
	})
	assert.Equal(t, reqID, snB.GetFriendRequestReceived().GetRequest().GetRequestId())

	// A's both devices receive FriendRequestSent.
	for _, ws := range []*WSClient{wsA1, wsA2} {
		sn := ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			return sn.GetFriendRequestSent() != nil
		})
		assert.Equal(t, reqID, sn.GetFriendRequestSent().RequestId)
	}

	// B accepts.
	_, err = env.Contact.AcceptFriendRequest(ctx, WithAuth(tokenB1, &apiv1.AcceptFriendRequestRequest{RequestId: reqID}))
	require.NoError(t, err)

	// All three devices receive FriendRequestAccepted.
	for _, ws := range []*WSClient{wsA1, wsA2, wsB1} {
		sn := ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			return sn.GetFriendRequestAccepted() != nil
		})
		assert.Equal(t, reqID, sn.GetFriendRequestAccepted().GetRequest().GetRequestId())
	}
}

func TestContact_WS_FriendRequestRejectPush(t *testing.T) {
	phoneA := RandomPhone()
	phoneB := RandomPhone()

	_, tokenA1 := env.RegisterUserWithDevice(t, phoneA, "a-dev1")
	tokenA2 := env.LoginDevice(t, phoneA, "a-dev2")
	userIDB, tokenB1 := env.RegisterUserWithDevice(t, phoneB, "b-dev1")

	wsA1 := ConnectWS(t, env.GatewayWSURL, tokenA1, "a-dev1")
	wsA2 := ConnectWS(t, env.GatewayWSURL, tokenA2, "a-dev2")
	wsB1 := ConnectWS(t, env.GatewayWSURL, tokenB1, "b-dev1")
	time.Sleep(300 * time.Millisecond)
	wsA1.DrainUpdates()
	wsA2.DrainUpdates()
	wsB1.DrainUpdates()

	ctx := context.Background()
	frResp, err := env.Contact.SendFriendRequest(ctx, WithAuth(tokenA1, &apiv1.SendFriendRequestRequest{
		TargetUserId: userIDB, Message: "reject test",
	}))
	require.NoError(t, err)
	reqID := frResp.Msg.RequestId

	wsA1.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool { return sn.GetFriendRequestSent() != nil })
	wsA2.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool { return sn.GetFriendRequestSent() != nil })
	wsB1.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool { return sn.GetFriendRequestReceived() != nil })

	_, err = env.Contact.RejectFriendRequest(ctx, WithAuth(tokenB1, &apiv1.RejectFriendRequestRequest{RequestId: reqID}))
	require.NoError(t, err)

	// All three devices receive FriendRequestRejected.
	for _, ws := range []*WSClient{wsA1, wsA2, wsB1} {
		sn := ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			return sn.GetFriendRequestRejected() != nil
		})
		assert.Equal(t, reqID, sn.GetFriendRequestRejected().RequestId)
	}
}

func TestContact_WS_DeletePush(t *testing.T) {
	wsA1, wsA2, wsB1, _, tokenA1, _ := setupThreeDevices(t)
	ctx := context.Background()

	_, err := env.Contact.DeleteContact(ctx, WithAuth(tokenA1, &apiv1.DeleteContactRequest{ContactUserId: wsB1.userID}))
	require.NoError(t, err)

	for _, ws := range []*WSClient{wsA1, wsA2} {
		sn := ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool { return sn.GetContactDeleted() != nil })
		assert.Equal(t, wsB1.userID, sn.GetContactDeleted().PeerUserId)
	}

	time.Sleep(1 * time.Second)
	for _, u := range wsB1.DrainUpdates() {
		assert.Nil(t, u.GetSnUpdate().GetContactDeleted(), "peer should not receive ContactDeleted")
	}
}

func TestContact_WS_AliasPush(t *testing.T) {
	wsA1, wsA2, wsB1, _, tokenA1, _ := setupThreeDevices(t)
	ctx := context.Background()

	alias := "my-buddy"
	_, err := env.Contact.UpdateContactAlias(ctx, WithAuth(tokenA1, &apiv1.UpdateContactAliasRequest{
		ContactUserId: wsB1.userID, Alias: &alias,
	}))
	require.NoError(t, err)

	for _, ws := range []*WSClient{wsA1, wsA2} {
		sn := ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool { return sn.GetContactAliasUpdated() != nil })
		assert.Equal(t, "my-buddy", sn.GetContactAliasUpdated().NewAlias)
	}

	time.Sleep(1 * time.Second)
	for _, u := range wsB1.DrainUpdates() {
		assert.Nil(t, u.GetSnUpdate().GetContactAliasUpdated(), "peer should not receive alias update")
	}
}

func TestContact_WS_BlockUnblockPush(t *testing.T) {
	wsA1, wsA2, wsB1, _, tokenA1, _ := setupThreeDevices(t)
	ctx := context.Background()

	_, err := env.Contact.BlockUser(ctx, WithAuth(tokenA1, &apiv1.BlockUserRequest{TargetUserId: wsB1.userID}))
	require.NoError(t, err)

	for _, ws := range []*WSClient{wsA1, wsA2} {
		sn := ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			return sn.GetUserBlockToggled() != nil && sn.GetUserBlockToggled().IsBlocked
		})
		assert.Equal(t, wsB1.userID, sn.GetUserBlockToggled().TargetUserId)
	}

	time.Sleep(1 * time.Second)
	for _, u := range wsB1.DrainUpdates() {
		assert.Nil(t, u.GetSnUpdate().GetUserBlockToggled(), "target should not receive block notification")
	}

	_, err = env.Contact.UnblockUser(ctx, WithAuth(tokenA1, &apiv1.UnblockUserRequest{TargetUserId: wsB1.userID}))
	require.NoError(t, err)

	for _, ws := range []*WSClient{wsA1, wsA2} {
		ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			return sn.GetUserBlockToggled() != nil && !sn.GetUserBlockToggled().IsBlocked
		})
	}
}

// ── Greeting message tests ──

func TestContact_WS_GreetingOnAccept(t *testing.T) {
	phoneA := RandomPhone()
	phoneB := RandomPhone()

	userIDA, tokenA1 := env.RegisterUserWithDevice(t, phoneA, "a-dev1")
	tokenA2 := env.LoginDevice(t, phoneA, "a-dev2")
	userIDB, tokenB1 := env.RegisterUserWithDevice(t, phoneB, "b-dev1")

	wsA1 := ConnectWS(t, env.GatewayWSURL, tokenA1, "a-dev1")
	wsA2 := ConnectWS(t, env.GatewayWSURL, tokenA2, "a-dev2")
	wsB1 := ConnectWS(t, env.GatewayWSURL, tokenB1, "b-dev1")
	time.Sleep(300 * time.Millisecond)
	wsA1.DrainUpdates()
	wsA2.DrainUpdates()
	wsB1.DrainUpdates()

	ctx := context.Background()
	frResp, err := env.Contact.SendFriendRequest(ctx, WithAuth(tokenA1, &apiv1.SendFriendRequestRequest{
		TargetUserId: userIDB, Message: "hi",
	}))
	require.NoError(t, err)

	// Drain friend request events.
	wsA1.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool { return sn.GetFriendRequestSent() != nil })
	wsA2.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool { return sn.GetFriendRequestSent() != nil })
	wsB1.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool { return sn.GetFriendRequestReceived() != nil })

	// B accepts.
	_, err = env.Contact.AcceptFriendRequest(ctx, WithAuth(tokenB1, &apiv1.AcceptFriendRequestRequest{
		RequestId: frResp.Msg.RequestId,
	}))
	require.NoError(t, err)

	// Drain FriendRequestAccepted events.
	for _, ws := range []*WSClient{wsA1, wsA2, wsB1} {
		ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			return sn.GetFriendRequestAccepted() != nil
		})
	}

	convID := makePrivateConvID(userIDA, userIDB)

	// All three devices should receive the greeting message from B (acceptor).
	for _, ws := range []*WSClient{wsA1, wsA2, wsB1} {
		sn := ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			env := sn.GetMessageEnvelope()
			return env != nil && env.ConversationId == convID && env.SenderId == userIDB
		})
		assert.Equal(t, "We are now friends!", sn.GetMessageEnvelope().Body.GetText().Text)
		assert.Positive(t, sn.GetMessageEnvelope().MessageId)
	}
}

func TestContact_WS_GreetingOnAddAgent(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)

	// Add AgentRoot as contact.
	_, err := env.Contact.AddContact(ctx, WithAuth(tokenA, &apiv1.AddContactRequest{
		TargetUserId: agentRootUserID,
	}))
	require.NoError(t, err)

	// Wait for greeting message to be processed.
	time.Sleep(1 * time.Second)

	convID := makePrivateConvID(userIDA, agentRootUserID)

	// Verify the greeting message exists in history.
	histResp, err := env.Message.GetMessageHistory(ctx, WithAuth(tokenA, &apiv1.GetMessageHistoryRequest{
		ConversationId: convID, Limit: 10,
	}))
	require.NoError(t, err)
	require.NotEmpty(t, histResp.Msg.Messages, "expected greeting message in history")

	found := false
	for _, msg := range histResp.Msg.Messages {
		if msg.SenderId == agentRootUserID && msg.Body.GetText() != nil {
			assert.Equal(t, "Hi! I'm ready to help.", msg.Body.GetText().Text)
			found = true
			break
		}
	}
	assert.True(t, found, "greeting message from agent not found")
}

// makePrivateConvID computes the deterministic private conversation ID.
func makePrivateConvID(a, b int32) int64 {
	hi, lo := int64(a), int64(b)
	if lo > hi {
		hi, lo = lo, hi
	}
	return hi<<32 | lo
}

// ══════════════════════════════════════════════════════════════════
// Missing RPC tests
// ══════════════════════════════════════════════════════════════════

func TestContact_ListBlocked(t *testing.T) {
	ctx := context.Background()
	_, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	_ = tokenB

	// Block B.
	_, err := env.Contact.BlockUser(ctx, WithAuth(tokenA, &apiv1.BlockUserRequest{TargetUserId: userIDB}))
	require.NoError(t, err)

	// List blocked.
	resp, err := env.Contact.ListBlocked(ctx, WithAuth(tokenA, &apiv1.ListBlockedRequest{}))
	require.NoError(t, err)
	assert.NotEmpty(t, resp.Msg.Blocked)

	found := false
	for _, item := range resp.Msg.Blocked {
		if item.User.UserId == userIDB {
			found = true
			break
		}
	}
	assert.True(t, found, "blocked user not found in list")

	// Cleanup: unblock.
	_, err = env.Contact.UnblockUser(ctx, WithAuth(tokenA, &apiv1.UnblockUserRequest{TargetUserId: userIDB}))
	require.NoError(t, err)
}

func TestContact_ListPendingRequests(t *testing.T) {
	ctx := context.Background()
	_, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	_ = tokenB

	// A sends friend request to B.
	_, err := env.Contact.SendFriendRequest(ctx, WithAuth(tokenA, &apiv1.SendFriendRequestRequest{
		TargetUserId: userIDB, Message: "pending test",
	}))
	require.NoError(t, err)

	// B lists pending requests.
	resp, err := env.Contact.ListPendingRequests(ctx, WithAuth(tokenB, &apiv1.ListPendingRequestsRequest{Limit: 50}))
	require.NoError(t, err)
	assert.NotEmpty(t, resp.Msg.Items)
}

// ══════════════════════════════════════════════════════════════════
// Multi-device push tests
// ══════════════════════════════════════════════════════════════════

func TestContact_WS_AcceptMultiDevice(t *testing.T) {
	phoneA, phoneB := RandomPhone(), RandomPhone()
	userIDA, tokenA1 := env.RegisterUserWithDevice(t, phoneA, "ca-dev1")
	tokenA2 := env.LoginDevice(t, phoneA, "ca-dev2")
	userIDB, tokenB1 := env.RegisterUserWithDevice(t, phoneB, "cb-dev1")
	tokenB2 := env.LoginDevice(t, phoneB, "cb-dev2")

	wsA1 := ConnectWS(t, env.GatewayWSURL, tokenA1, "ca-dev1")
	wsA2 := ConnectWS(t, env.GatewayWSURL, tokenA2, "ca-dev2")
	wsB1 := ConnectWS(t, env.GatewayWSURL, tokenB1, "cb-dev1")
	wsB2 := ConnectWS(t, env.GatewayWSURL, tokenB2, "cb-dev2")
	time.Sleep(300 * time.Millisecond)
	wsA1.DrainUpdates()
	wsA2.DrainUpdates()
	wsB1.DrainUpdates()
	wsB2.DrainUpdates()

	ctx := context.Background()
	frResp, err := env.Contact.SendFriendRequest(ctx, WithAuth(tokenA1, &apiv1.SendFriendRequestRequest{
		TargetUserId: userIDB, Message: "multi-device",
	}))
	require.NoError(t, err)
	_ = userIDA

	// A's both devices should receive FriendRequestSentEvent.
	for _, ws := range []*WSClient{wsA1, wsA2} {
		ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			return sn.GetFriendRequestSent() != nil
		})
	}

	// B's both devices should receive FriendRequestReceivedEvent.
	for _, ws := range []*WSClient{wsB1, wsB2} {
		ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			return sn.GetFriendRequestReceived() != nil
		})
	}

	// B accepts from device 1.
	wsA1.DrainUpdates()
	wsA2.DrainUpdates()
	wsB1.DrainUpdates()
	wsB2.DrainUpdates()

	_, err = env.Contact.AcceptFriendRequest(ctx, WithAuth(tokenB1, &apiv1.AcceptFriendRequestRequest{
		RequestId: frResp.Msg.RequestId,
	}))
	require.NoError(t, err)

	// Both A devices should receive FriendRequestAcceptedEvent.
	for _, ws := range []*WSClient{wsA1, wsA2} {
		ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			return sn.GetFriendRequestAccepted() != nil
		})
	}

	// Both B devices should receive FriendRequestAcceptedEvent.
	for _, ws := range []*WSClient{wsB1, wsB2} {
		ws.WaitForSnUpdate(wsTimeout, func(sn *sharedv1.SnUpdate) bool {
			return sn.GetFriendRequestAccepted() != nil
		})
	}
}

// ══════════════════════════════════════════════════════════════════
// Error scenario tests
// ══════════════════════════════════════════════════════════════════

func TestContact_Error_CannotAddSelf(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)

	_, err := env.Contact.SendFriendRequest(ctx, WithAuth(tokenA, &apiv1.SendFriendRequestRequest{
		TargetUserId: userIDA, Message: "self",
	}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodeInvalidArgument)
}

func TestContact_Error_DuplicateFriendRequest(t *testing.T) {
	ctx := context.Background()
	_, tokenA := env.RegisterUser(t)
	userIDB, _ := env.RegisterUser(t)

	_, err := env.Contact.SendFriendRequest(ctx, WithAuth(tokenA, &apiv1.SendFriendRequestRequest{
		TargetUserId: userIDB, Message: "first",
	}))
	require.NoError(t, err)

	// Send again → should fail with FRIEND_REQUEST_EXISTS.
	_, err = env.Contact.SendFriendRequest(ctx, WithAuth(tokenA, &apiv1.SendFriendRequestRequest{
		TargetUserId: userIDB, Message: "second",
	}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodeAlreadyExists)
}

func TestContact_Error_AlreadyContacts(t *testing.T) {
	ctx := context.Background()
	userIDA, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)
	_ = env.MakeFriends(t, tokenA, tokenB, userIDA, userIDB)

	// Send friend request to existing contact → should fail.
	_, err := env.Contact.SendFriendRequest(ctx, WithAuth(tokenA, &apiv1.SendFriendRequestRequest{
		TargetUserId: userIDB, Message: "again",
	}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodeAlreadyExists)
}

func TestContact_Error_BlockedUserRequest(t *testing.T) {
	ctx := context.Background()
	_, tokenA := env.RegisterUser(t)
	userIDB, tokenB := env.RegisterUser(t)

	// B blocks A.
	_, err := env.Contact.BlockUser(ctx, WithAuth(tokenB, &apiv1.BlockUserRequest{TargetUserId: wsUserID(tokenA)}))
	require.NoError(t, err)

	// A tries to send friend request to B → should fail with USER_BLOCKED.
	_, err = env.Contact.SendFriendRequest(ctx, WithAuth(tokenA, &apiv1.SendFriendRequestRequest{
		TargetUserId: userIDB, Message: "blocked",
	}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodePermissionDenied)
}

func TestContact_Error_UseAddContactForAgent(t *testing.T) {
	ctx := context.Background()
	_, tokenA := env.RegisterUser(t)

	// Try SendFriendRequest to Agent → should fail with USE_ADD_CONTACT.
	_, err := env.Contact.SendFriendRequest(ctx, WithAuth(tokenA, &apiv1.SendFriendRequestRequest{
		TargetUserId: agentRootUserID, Message: "agent",
	}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodeFailedPrecondition)
}

func TestContact_Error_UseSendFriendRequestForUser(t *testing.T) {
	ctx := context.Background()
	_, tokenA := env.RegisterUser(t)
	userIDB, _ := env.RegisterUser(t)

	// Try AddContact for a regular user → should fail with USE_SEND_FRIEND_REQUEST.
	_, err := env.Contact.AddContact(ctx, WithAuth(tokenA, &apiv1.AddContactRequest{
		TargetUserId: userIDB,
	}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodeFailedPrecondition)
}

func TestContact_Error_AlreadyBlocked(t *testing.T) {
	ctx := context.Background()
	_, tokenA := env.RegisterUser(t)
	userIDB, _ := env.RegisterUser(t)

	_, err := env.Contact.BlockUser(ctx, WithAuth(tokenA, &apiv1.BlockUserRequest{TargetUserId: userIDB}))
	require.NoError(t, err)

	// Block again → should fail with ALREADY_BLOCKED.
	_, err = env.Contact.BlockUser(ctx, WithAuth(tokenA, &apiv1.BlockUserRequest{TargetUserId: userIDB}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodeAlreadyExists)
}

func TestContact_Error_NotBlocked(t *testing.T) {
	ctx := context.Background()
	_, tokenA := env.RegisterUser(t)
	userIDB, _ := env.RegisterUser(t)

	// Unblock without blocking → should fail with NOT_BLOCKED.
	_, err := env.Contact.UnblockUser(ctx, WithAuth(tokenA, &apiv1.UnblockUserRequest{TargetUserId: userIDB}))
	require.Error(t, err)
	assertConnectCode(t, err, connect.CodeFailedPrecondition)
}

// wsUserID extracts user ID from a token by calling GetProfile.
func wsUserID(token string) int32 {
	ctx := context.Background()
	resp, err := env.User.GetProfile(ctx, WithAuth(token, &apiv1.GetProfileRequest{}))
	if err != nil {
		return 0
	}
	return resp.Msg.Profile.UserId
}

func TestContact_ReaddAfterOneSidedDelete(t *testing.T) {
	ctx := context.Background()
	a, ta := env.RegisterUser(t)
	b, tb := env.RegisterUser(t)
	env.MakeFriends(t, ta, tb, a, b)
	alias := "preserved"
	_, err := env.Contact.UpdateContactAlias(ctx, WithAuth(tb, &apiv1.UpdateContactAliasRequest{ContactUserId: a, Alias: &alias}))
	require.NoError(t, err)
	_, err = env.Contact.DeleteContact(ctx, WithAuth(ta, &apiv1.DeleteContactRequest{ContactUserId: b}))
	require.NoError(t, err)
	req, err := env.Contact.SendFriendRequest(ctx, WithAuth(ta, &apiv1.SendFriendRequestRequest{TargetUserId: b}))
	require.NoError(t, err)

	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			_, acceptErr := env.Contact.AcceptFriendRequest(ctx, WithAuth(tb, &apiv1.AcceptFriendRequestRequest{RequestId: req.Msg.RequestId}))
			results <- acceptErr
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.True(t, kxerr.Is(second, kxerr.ErrFriendRequestHandled))
	_, err = env.Contact.RejectFriendRequest(ctx, WithAuth(tb, &apiv1.RejectFriendRequestRequest{RequestId: req.Msg.RequestId}))
	require.True(t, kxerr.Is(err, kxerr.ErrFriendRequestHandled))
	for _, tc := range []struct {
		token string
		peer  int32
		alias string
	}{{ta, b, ""}, {tb, a, alias}} {
		res, listErr := env.Contact.ListContacts(ctx, WithAuth(tc.token, &apiv1.ListContactsRequest{}))
		require.NoError(t, listErr)
		var count int
		for _, c := range res.Msg.Contacts {
			if c.GetUser().GetUserId() == tc.peer {
				count++
				assert.Equal(t, tc.alias, c.GetAlias())
			}
		}
		require.Equal(t, 1, count)
	}
}
