package message

import (
	"connectrpc.com/connect"
	"context"
	"github.com/kerynex/kerynex-server/internal/middleware"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
)

func (h *Handler) SetMessageReaction(ctx context.Context, req *connect.Request[apiv1.SetMessageReactionRequest]) (*connect.Response[apiv1.SetMessageReactionResponse], error) {
	view, err := h.svc.SetReaction(ctx, middleware.MustFromContext(ctx).UserID, req.Msg.ConversationId, req.Msg.MessageId, req.Msg.Emoji, true)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.SetMessageReactionResponse{Reactions: view}), nil
}

func (h *Handler) RemoveMessageReaction(ctx context.Context, req *connect.Request[apiv1.RemoveMessageReactionRequest]) (*connect.Response[apiv1.RemoveMessageReactionResponse], error) {
	view, err := h.svc.SetReaction(ctx, middleware.MustFromContext(ctx).UserID, req.Msg.ConversationId, req.Msg.MessageId, req.Msg.Emoji, false)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.RemoveMessageReactionResponse{Reactions: view}), nil
}

func (h *Handler) ListMessageReactors(ctx context.Context, req *connect.Request[apiv1.ListMessageReactorsRequest]) (*connect.Response[apiv1.ListMessageReactorsResponse], error) {
	ids, more, err := h.svc.ListReactors(ctx, middleware.MustFromContext(ctx).UserID, req.Msg.ConversationId, req.Msg.MessageId, req.Msg.Emoji, req.Msg.AfterUserId, int(req.Msg.Limit))
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	users, err := h.users.BatchGetUserInfoProto(ctx, ids)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	byID := map[int32]*sharedv1.UserInfo{}
	for _, u := range users {
		byID[u.UserId] = u
	}
	ordered := make([]*sharedv1.UserInfo, 0, len(ids))
	var next int32
	for _, id := range ids {
		next = id
		if u := byID[id]; u != nil {
			ordered = append(ordered, u)
		}
	}
	return connect.NewResponse(&apiv1.ListMessageReactorsResponse{Users: ordered, HasMore: more, NextUserId: next}), nil
}
