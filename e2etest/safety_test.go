//go:build e2e

package e2etest

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	api "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	shared "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/require"
)

func shareTest(t *testing.T, token string, conv, id int64, agent int32, edited bool) int64 {
	t.Helper()
	ctx := t.Context()
	require.Eventually(t, func() bool {
		r, e := env.Message.GetMessage(ctx, WithAuth(token, &api.GetMessageRequest{ConversationId: conv, MessageId: id}))
		return e == nil && r.Msg.Message.Edited == edited
	}, 5*time.Second, 40*time.Millisecond)
	g, err := env.Safety.GrantAgentAccess(ctx, WithAuth(token, &api.GrantAgentAccessRequest{ConversationId: conv, MessageId: id, AgentId: agent, TtlSeconds: 3600}))
	require.NoError(t, err)
	return g.Msg.Grant.GrantId
}
func TestSafety(t *testing.T) {
	ctx := t.Context()
	ag := setupTestAgent(t)
	a := ag.userToken
	phone := RandomPhone()
	old, other := env.RegisterUserWithDevice(t, phone, "safety-first")
	otherSession := env.LoginDevice(t, phone, "safety-second")
	c := ag.convID
	res, err := env.Message.SendMessage(ctx, WithAuth(a, &api.SendMessageRequest{ConversationId: c, ClientMessageId: 1234567, Body: &shared.MessageBody{Type: shared.MessageType_MESSAGE_TYPE_TEXT, Content: &shared.MessageBody_Text{Text: &shared.TextContent{Text: "private"}}}}))
	require.NoError(t, err)
	mid := res.Msg.MessageId
	q := &api.GetMessageRequest{ConversationId: c, MessageId: mid}
	require.Eventually(t, func() bool { _, err = env.Message.GetMessage(ctx, WithAuth(a, q)); return err == nil }, 5*time.Second, 40*time.Millisecond)
	read := func() error { _, e := env.Message.GetMessage(ctx, WithAuth(ag.token, q)); return e }
	require.Error(t, read())
	_, err = env.Safety.ReportMessage(ctx, WithAuth(other, &api.ReportMessageRequest{ConversationId: c, MessageId: mid, Reason: "spam"}))
	require.Error(t, err)
	_, err = env.Safety.ListCases(ctx, WithAuth(ag.token, &api.ListCasesRequest{}))
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	// Unshared messages must not leak through automatic fan-out.
	require.Never(t, func() bool {
		for _, update := range ag.webhook.drainEvents() {
			if agentMessage(c, mid, shared.MessageType_MESSAGE_TYPE_TEXT, false)(update) {
				return true
			}
		}
		return false
	}, 400*time.Millisecond, 25*time.Millisecond)
	grant := shareTest(t, a, c, mid, ag.agentUserID, false)
	require.NoError(t, read())
	grants, err := env.Safety.ListAgentGrants(ctx, WithAuth(a, &api.ListAgentGrantsRequest{}))
	require.NoError(t, err)
	require.Len(t, grants.Msg.Grants, 1)
	for _, token := range []string{other, a} {
		_, err = env.Safety.RevokeAgentAccess(ctx, WithAuth(token, &api.RevokeAgentAccessRequest{GrantId: grant}))
		require.NoError(t, err)
		if token == other {
			require.NoError(t, read())
		} else {
			require.Error(t, read())
		}
	}
	history, err := env.Message.GetMessageHistory(ctx, WithAuth(a, &api.GetMessageHistoryRequest{ConversationId: c, Limit: 10}))
	require.NoError(t, err)
	var target int64
	for _, m := range history.Msg.Messages {
		if m.SenderId == ag.agentUserID {
			target = m.MessageId
		}
	}
	require.Positive(t, target)
	var receipt int64
	for range 2 {
		report, e := env.Safety.ReportMessage(ctx, WithAuth(a, &api.ReportMessageRequest{ConversationId: c, MessageId: target, Reason: "spam"}))
		require.NoError(t, e)
		if receipt != 0 {
			require.Equal(t, receipt, report.Msg.Receipt.CaseId)
		}
		receipt = report.Msg.Receipt.CaseId
	}
	_, err = env.Safety.ContactSupport(ctx, WithAuth(a, &api.ContactSupportRequest{Detail: "test support"}))
	require.NoError(t, err)
	for _, token := range []string{a, other} {
		result, e := env.Safety.ListCases(ctx, WithAuth(token, &api.ListCasesRequest{}))
		require.NoError(t, e)
		if token == other {
			require.Empty(t, result.Msg.Cases)
		} else {
			require.Len(t, result.Msg.Cases, 2)
		}
	}
	if binary := os.Getenv("KERYNEX_TEST_ADMIN"); binary != "" {
		decide := func(action string) error {
			cmd := exec.CommandContext(ctx, binary, "cases", "--config", "/cfg/server.yaml", strconv.FormatInt(receipt, 10), action)
			cmd.Stdin = strings.NewReader("case reviewed")
			return cmd.Run()
		}
		send := func() error {
			_, e := env.Message.SendMessage(ctx, WithAuth(ag.token, &api.SendMessageRequest{ConversationId: c, ClientMessageId: time.Now().UnixNano(), Body: &shared.MessageBody{Type: shared.MessageType_MESSAGE_TYPE_TEXT, Content: &shared.MessageBody_Text{Text: &shared.TextContent{Text: "test restriction"}}}}))
			return e
		}
		require.NoError(t, decide("inspect"))
		require.NoError(t, decide("restrict"))
		require.Error(t, decide("inspect"))
		require.Error(t, decide("dismiss"))
		require.Error(t, send())
		require.NoError(t, decide("restore"))
		require.NoError(t, send())
		cases, e := env.Safety.ListCases(ctx, WithAuth(a, &api.ListCasesRequest{}))
		require.NoError(t, e)
		require.Equal(t, "restored", cases.Msg.Cases[1].Status)
		require.Equal(t, "case reviewed", cases.Msg.Cases[1].Response)
	}
	challenge, err := env.Safety.RequestAccountDeletion(ctx, WithAuth(other, &api.RequestAccountDeletionRequest{}))
	require.NoError(t, err)
	request := &api.DeleteAccountRequest{Challenge: challenge.Msg.Challenge, Code: testVerifyCode}
	_, err = env.Safety.DeleteAccount(ctx, WithAuth(other, request))
	require.Error(t, err)
	request.Confirm = true
	_, err = env.Safety.DeleteAccount(ctx, WithAuth(other, request))
	require.NoError(t, err)
	_, err = env.Safety.ListCases(ctx, WithAuth(other, &api.ListCasesRequest{}))
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))

	_, err = env.Safety.ListCases(ctx, WithAuth(otherSession, &api.ListCasesRequest{}))
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	fresh, freshSession := env.RegisterUserWithDevice(t, phone, "safety-first")
	require.NotEqual(t, old, fresh)
	_, err = env.Safety.DeleteAccount(ctx, WithAuth(freshSession, request))
	require.Error(t, err)
	owned, e := env.Safety.RequestAccountDeletion(ctx, WithAuth(a, &api.RequestAccountDeletionRequest{}))
	require.NoError(t, e)
	_, e = env.Safety.DeleteAccount(ctx, WithAuth(a, &api.DeleteAccountRequest{Challenge: owned.Msg.Challenge, Confirm: true, Code: testVerifyCode}))
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(e))
	for range 20 {
		_, err = env.Safety.ContactSupport(ctx, WithAuth(freshSession, &api.ContactSupportRequest{Detail: "test"}))
		require.NoError(t, err)
	}
	_, err = env.Safety.ContactSupport(ctx, WithAuth(freshSession, &api.ContactSupportRequest{Detail: "test"}))
	require.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(err))
}
