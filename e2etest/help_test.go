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

func TestWebErasure(t *testing.T) {
	ctx := t.Context()
	email := fmt.Sprintf("case%d@example.com", time.Now().UnixNano())
	challenge := func(p string) string {
		r, e := env.Help.RequestHelpCode(ctx, connect.NewRequest(&api.RequestHelpCodeRequest{Email: email, Purpose: p}))
		require.NoError(t, e)
		return r.Msg.Challenge
	}
	erase := func(c string, confirm bool) error {
		_, e := env.Help.DeleteByEmail(ctx, connect.NewRequest(&api.DeleteByEmailRequest{Challenge: c, Code: testVerifyCode, Confirm: confirm}))
		return e
	}
	support := challenge("support")
	require.Error(t, erase(support, true))
	result, e := env.Help.SubmitHelp(ctx, connect.NewRequest(&api.SubmitHelpRequest{Challenge: support, Code: testVerifyCode, Detail: "private"}))
	require.NoError(t, e)
	status, e := env.Help.ReadHelp(ctx, connect.NewRequest(&api.ReadHelpRequest{Receipt: result.Msg.Receipt}))
	require.NoError(t, e)
	require.Equal(t, result.Msg.CaseId, status.Msg.CaseId)
	require.Empty(t, status.Msg.Response)
	_, e = env.Help.SubmitHelp(ctx, connect.NewRequest(&api.SubmitHelpRequest{Challenge: support, Code: testVerifyCode, Detail: "reused"}))
	require.Error(t, e)
	_, e = env.Help.ReadHelp(ctx, connect.NewRequest(&api.ReadHelpRequest{Receipt: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}))
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(e))
	stale := challenge("delete")
	login := func() *api.VerifyCodeResponse {
		code, e := env.Auth.RequestVerifyCode(ctx, connect.NewRequest(&api.RequestVerifyCodeRequest{IdentityType: api.IdentityType_IDENTITY_TYPE_EMAIL, IdentityValue: email}))
		require.NoError(t, e)
		r, e := env.Auth.VerifyCode(ctx, connect.NewRequest(&api.VerifyCodeRequest{VerifyToken: code.Msg.VerifyToken, Code: testVerifyCode, DeviceInfo: &api.DeviceInput{DeviceId: "web-test", DeviceType: shared.DeviceType_DEVICE_TYPE_CLI, DeviceName: "client"}}))
		require.NoError(t, e)
		return r.Msg
	}
	a := login()
	require.NoError(t, erase(stale, true))
	b, token := env.RegisterUser(t)
	chat := env.MakeFriends(t, a.AccessToken, token, a.UserId, b)
	sent, e := env.Message.SendMessage(ctx, WithAuth(a.AccessToken, &api.SendMessageRequest{ConversationId: chat, ClientMessageId: 1024, Body: &shared.MessageBody{Type: shared.MessageType_MESSAGE_TYPE_TEXT, Content: &shared.MessageBody_Text{Text: &shared.TextContent{Text: "purge this text"}}}}))
	require.NoError(t, e)
	read := func() *shared.MessageEnvelope {
		r, err := env.Message.GetMessage(ctx, WithAuth(token, &api.GetMessageRequest{ConversationId: chat, MessageId: sent.Msg.MessageId}))
		if err != nil {
			return nil
		}
		return r.Msg.Message
	}
	require.Eventually(t, func() bool { return read().GetBody().GetText() != nil }, 5*time.Second, 50*time.Millisecond)
	preview := func() *shared.MessageEnvelope {
		list, err := env.Conversation.ListConversations(ctx, WithAuth(token, &api.ListConversationsRequest{}))
		require.NoError(t, err)
		for _, m := range list.Msg.Messages {
			if m.ConversationId == chat {
				return m
			}
		}
		return nil
	}
	require.Eventually(t, func() bool { return preview().GetBody().GetText() != nil }, 5*time.Second, 50*time.Millisecond)
	reply, e := env.Message.SendMessage(ctx, WithAuth(token, &api.SendMessageRequest{
		ConversationId: chat, ClientMessageId: 1025, ReplyToMessageId: &sent.Msg.MessageId,
		Body: &shared.MessageBody{Type: shared.MessageType_MESSAGE_TYPE_TEXT, Content: &shared.MessageBody_Text{Text: &shared.TextContent{Text: "reply"}}},
	}))
	require.NoError(t, e)
	parent := func() *shared.ReplyContext {
		r, err := env.Message.GetMessage(ctx, WithAuth(token, &api.GetMessageRequest{ConversationId: chat, MessageId: reply.Msg.MessageId}))
		if err != nil {
			return nil
		}
		return r.Msg.Message.GetReplyTo()
	}
	require.Eventually(t, func() bool { return parent().GetContentPreview() == "purge this text" }, 5*time.Second, 50*time.Millisecond)
	last, e := env.Message.SendMessage(ctx, WithAuth(a.AccessToken, &api.SendMessageRequest{
		ConversationId: chat, ClientMessageId: 1026,
		Body: &shared.MessageBody{Type: shared.MessageType_MESSAGE_TYPE_TEXT, Content: &shared.MessageBody_Text{Text: &shared.TextContent{Text: "last preview"}}},
	}))
	require.NoError(t, e)
	require.Eventually(t, func() bool { return preview().GetMessageId() == last.Msg.MessageId }, 5*time.Second, 50*time.Millisecond)
	code := challenge("delete")
	require.Error(t, erase(code, false))
	require.NoError(t, erase(code, true))
	if m := preview(); m != nil {
		require.NotNil(t, m.Body.GetRecalled())
	}
	p := parent()
	require.Equal(t, sent.Msg.MessageId, p.GetMessageId())
	require.Empty(t, p.GetContentPreview())
	require.Zero(t, p.GetSenderId())
	require.Error(t, erase(code, true))
	_, e = env.Safety.ListCases(ctx, WithAuth(a.AccessToken, &api.ListCasesRequest{}))
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(e))
	require.Eventually(t, func() bool { return read().GetBody().GetRecalled() != nil }, 45*time.Second, 200*time.Millisecond)
	require.Eventually(t, func() bool {
		diff, err := env.Sync.GetDifference(ctx, WithAuth(token, &api.GetDifferenceRequest{}))
		if err != nil {
			return false
		}
		found := false
		for _, update := range diff.Msg.Updates {
			m := update.GetMessageEnvelope()
			if m.GetConversationId() == chat && m.GetMessageId() == sent.Msg.MessageId {
				if m.GetBody().GetRecalled() == nil {
					return false
				}
				found = true
			}
		}
		return found
	}, 5*time.Second, 100*time.Millisecond)
	require.NotEqual(t, a.UserId, login().UserId)
}
