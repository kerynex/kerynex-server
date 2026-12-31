// Package message implements the MessageService.
package message

import (
	"context"

	"connectrpc.com/connect"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	"github.com/kerynex/kerynex-proto/gen/go/api/v1/apiv1connect"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/middleware"
)

// UserInfoLookup provides batch user info for related_users.
type UserInfoLookup interface {
	BatchGetUserInfoProto(ctx context.Context, ids []int32) ([]*sharedv1.UserInfo, error)
}

// Handler implements the MessageService Connect RPC handler.
type Handler struct {
	apiv1connect.UnimplementedMessageServiceHandler
	svc     *Service
	streams *StreamService
	users   UserInfoLookup
}

// NewHandler creates a new message handler.
func NewHandler(svc *Service, streams *StreamService, users UserInfoLookup) *Handler {
	return &Handler{svc: svc, streams: streams, users: users}
}

func (h *Handler) SendMessage(ctx context.Context, req *connect.Request[apiv1.SendMessageRequest]) (*connect.Response[apiv1.SendMessageResponse], error) {
	id := middleware.MustFromContext(ctx)

	params := &SendMessageParams{
		ClientMessageID: req.Msg.ClientMessageId,
		ConversationID:  req.Msg.ConversationId,
		Body:            req.Msg.Body,
		AgentSend:       id.TokenType == middleware.TokenTypeAgent,
	}
	if req.Msg.ReplyToMessageId != nil {
		params.ReplyToMessageID = req.Msg.ReplyToMessageId
	}
	receipt, err := h.svc.SendMessage(ctx, id.UserID, params)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(receipt), nil
}

func (h *Handler) EditMessage(ctx context.Context, req *connect.Request[apiv1.EditMessageRequest]) (*connect.Response[apiv1.EditMessageResponse], error) {
	id := middleware.MustFromContext(ctx)
	updatedAt, err := h.svc.EditMessage(ctx, id.UserID, req.Msg.ConversationId, req.Msg.MessageId, req.Msg.NewBody)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.EditMessageResponse{UpdatedAt: updatedAt}), nil
}

func (h *Handler) RecallMessage(ctx context.Context, req *connect.Request[apiv1.RecallMessageRequest]) (*connect.Response[apiv1.RecallMessageResponse], error) {
	id := middleware.MustFromContext(ctx)
	if err := h.svc.RecallMessage(ctx, id.UserID, req.Msg.ConversationId, req.Msg.MessageId); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.RecallMessageResponse{}), nil
}

func (h *Handler) DeleteMessages(ctx context.Context, req *connect.Request[apiv1.DeleteMessagesRequest]) (*connect.Response[apiv1.DeleteMessagesResponse], error) {
	id := middleware.MustFromContext(ctx)
	count, err := h.svc.DeleteMessages(ctx, id.UserID, req.Msg.ConversationId, req.Msg.MessageIds)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.DeleteMessagesResponse{DeletedCount: count}), nil
}

func (h *Handler) DeleteHistory(ctx context.Context, req *connect.Request[apiv1.DeleteHistoryRequest]) (*connect.Response[apiv1.DeleteHistoryResponse], error) {
	id := middleware.MustFromContext(ctx)
	if err := h.svc.DeleteHistory(ctx, id.UserID, req.Msg.ConversationId, req.Msg.UpToMessageId); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.DeleteHistoryResponse{}), nil
}

func (h *Handler) GetMessage(ctx context.Context, req *connect.Request[apiv1.GetMessageRequest]) (*connect.Response[apiv1.GetMessageResponse], error) {
	id := middleware.MustFromContext(ctx)
	msg, err := h.svc.GetMessage(ctx, id.UserID, req.Msg.ConversationId, req.Msg.MessageId)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.GetMessageResponse{Message: msg}), nil
}

func (h *Handler) GetMessageHistory(ctx context.Context, req *connect.Request[apiv1.GetMessageHistoryRequest]) (*connect.Response[apiv1.GetMessageHistoryResponse], error) {
	id := middleware.MustFromContext(ctx)
	messages, hasMore, err := h.svc.GetMessageHistory(ctx, id.UserID, req.Msg.ConversationId, req.Msg.BeforeMessageId, req.Msg.AfterMessageId, int(req.Msg.Limit))
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.GetMessageHistoryResponse{
		Messages:     messages,
		HasMore:      hasMore,
		RelatedUsers: h.relatedUsers(ctx, messages),
	}), nil
}

func (h *Handler) SubmitCardAction(ctx context.Context, req *connect.Request[apiv1.SubmitCardActionRequest]) (*connect.Response[apiv1.SubmitCardActionResponse], error) {
	id := middleware.MustFromContext(ctx)
	actionID, err := h.svc.SubmitCardAction(ctx, id.UserID, req.Msg.ConversationId, req.Msg.MessageId, req.Msg.ActionData, req.Msg.Verb)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.SubmitCardActionResponse{ActionId: actionID}), nil
}

// ── Agent streaming (agent_only) ──

func (h *Handler) PushStreamDelta(ctx context.Context, req *connect.Request[apiv1.PushStreamDeltaRequest]) (*connect.Response[apiv1.PushStreamDeltaResponse], error) {
	id := middleware.MustFromContext(ctx)
	if err := h.streams.PushDelta(ctx, id.UserID, req.Msg.ConversationId, req.Msg.MessageId, req.Msg.Seq, req.Msg.Delta); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.PushStreamDeltaResponse{}), nil
}

func (h *Handler) EndStream(ctx context.Context, req *connect.Request[apiv1.EndStreamRequest]) (*connect.Response[apiv1.EndStreamResponse], error) {
	id := middleware.MustFromContext(ctx)
	if err := h.streams.EndStream(ctx, id.UserID, req.Msg.ConversationId, req.Msg.MessageId, req.Msg.AccumulatedText, req.Msg.Entities); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.EndStreamResponse{}), nil
}

func (h *Handler) ErrorStream(ctx context.Context, req *connect.Request[apiv1.ErrorStreamRequest]) (*connect.Response[apiv1.ErrorStreamResponse], error) {
	id := middleware.MustFromContext(ctx)
	if err := h.streams.ErrorStream(ctx, id.UserID, req.Msg.ConversationId, req.Msg.MessageId, req.Msg.ErrorMessage); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.ErrorStreamResponse{}), nil
}

// ── Agent card action (agent_only) ──

func (h *Handler) AnswerCardAction(ctx context.Context, req *connect.Request[apiv1.AnswerCardActionRequest]) (*connect.Response[apiv1.AnswerCardActionResponse], error) {
	id := middleware.MustFromContext(ctx)
	if err := h.svc.AnswerCardAction(ctx, id.UserID, req.Msg.ConversationId, req.Msg.MessageId, req.Msg.ActionId, req.Msg.Text, req.Msg.ShowAlert); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.AnswerCardActionResponse{}), nil
}

func (h *Handler) relatedUsers(ctx context.Context, messages []*sharedv1.MessageEnvelope) []*sharedv1.UserInfo {
	// Collect unique sender IDs for related_users.
	seen := make(map[int32]struct{})
	for _, m := range messages {
		if m.SenderId != 0 {
			seen[m.SenderId] = struct{}{}
		}
		if m.ReplyTo != nil && m.ReplyTo.SenderId != 0 {
			seen[m.ReplyTo.SenderId] = struct{}{}
		}
	}
	senderIDs := make([]int32, 0, len(seen))
	for uid := range seen {
		senderIDs = append(senderIDs, uid)
	}
	var relatedUsers []*sharedv1.UserInfo
	if len(senderIDs) > 0 {
		relatedUsers, _ = h.users.BatchGetUserInfoProto(ctx, senderIDs)
	}

	return relatedUsers
}

func (h *Handler) GetThreadHistory(ctx context.Context, req *connect.Request[apiv1.GetThreadHistoryRequest]) (*connect.Response[apiv1.GetThreadHistoryResponse], error) {
	id := middleware.MustFromContext(ctx)
	page, err := h.svc.GetThreadHistory(ctx, id.UserID, req.Msg)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	messages := page.Replies
	if page.Root != nil {
		messages = append(messages, page.Root)
	}
	page.RelatedUsers = h.relatedUsers(ctx, messages)
	return connect.NewResponse(page), nil
}
