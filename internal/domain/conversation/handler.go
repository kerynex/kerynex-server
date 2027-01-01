// Package conversation implements the ConversationService.
package conversation

import (
	"context"

	"connectrpc.com/connect"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	"github.com/kerynex/kerynex-proto/gen/go/api/v1/apiv1connect"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/middleware"
)

// Handler implements the ConversationService Connect RPC handler.
type Handler struct {
	apiv1connect.UnimplementedConversationServiceHandler
	svc      *Service
	users    UserInfoLookup
	groups   GroupInfoLookup
	messages MessageLookup
}

// UserInfoLookup provides batch user info for related_users.
type UserInfoLookup interface {
	BatchGetUserInfoProto(ctx context.Context, ids []int32) ([]*sharedv1.UserInfo, error)
}

// GroupInfoLookup provides batch group info for related_groups.
type GroupInfoLookup interface {
	BatchGetGroupInfo(ctx context.Context, ids []int32) ([]*sharedv1.GroupInfo, error)
}

// MessageLookup provides message retrieval for conversation list enrichment.
type MessageLookup interface {
	RedactUnavailable(ctx context.Context, rows []*sharedv1.MessageEnvelope) error
	GetMessage(ctx context.Context, conversationID, messageID int64) (*sharedv1.MessageEnvelope, error)
}

// NewHandler creates a new conversation handler.
func NewHandler(svc *Service, users UserInfoLookup, groups GroupInfoLookup, messages MessageLookup) *Handler {
	return &Handler{svc: svc, users: users, groups: groups, messages: messages}
}

func (h *Handler) GetConversation(ctx context.Context, req *connect.Request[apiv1.GetConversationRequest]) (*connect.Response[apiv1.GetConversationResponse], error) {
	id := middleware.MustFromContext(ctx)
	c, err := h.svc.GetUserConversation(ctx, id.UserID, req.Msg.ConversationId)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.GetConversationResponse{
		Conversation: c.ToProto(),
	}), nil
}

func (h *Handler) ListConversations(ctx context.Context, req *connect.Request[apiv1.ListConversationsRequest]) (*connect.Response[apiv1.ListConversationsResponse], error) {
	id := middleware.MustFromContext(ctx)
	var beforeTime *int64
	if req.Msg.BeforeTime != nil {
		beforeTime = req.Msg.BeforeTime
	}
	convs, hasMore, err := h.svc.ListUserConversations(ctx, id.UserID, beforeTime, int(req.Msg.Limit))
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}

	protoConvs := make([]*sharedv1.ConversationInfo, len(convs))
	var userIDs []int32
	var groupIDs []int32
	for i, c := range convs {
		protoConvs[i] = c.ToProto()
		if c.Type == 1 { // PRIVATE
			userIDs = append(userIDs, c.PeerID)
		} else { // GROUP
			groupIDs = append(groupIDs, int32(c.ID)) //nolint:gosec
		}
	}

	// Fetch the latest message for each conversation.
	var messages []*sharedv1.MessageEnvelope
	for _, c := range convs {
		if id.TokenType == middleware.TokenTypeAgent || c.LastMessageID <= 0 {
			continue
		}
		msg, err := h.messages.GetMessage(ctx, c.ID, c.LastMessageID)
		if err != nil || msg == nil {
			continue
		}
		messages = append(messages, msg)
		if msg.SenderId != 0 {
			userIDs = append(userIDs, msg.SenderId)
		}
	}

	if err := h.messages.RedactUnavailable(ctx, messages); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	var relatedUsers []*sharedv1.UserInfo
	if len(userIDs) > 0 {
		relatedUsers, _ = h.users.BatchGetUserInfoProto(ctx, userIDs)
	}
	var relatedGroups []*sharedv1.GroupInfo
	if len(groupIDs) > 0 {
		relatedGroups, _ = h.groups.BatchGetGroupInfo(ctx, groupIDs)
	}

	return connect.NewResponse(&apiv1.ListConversationsResponse{
		Conversations: protoConvs,
		HasMore:       hasMore,
		RelatedUsers:  relatedUsers,
		RelatedGroups: relatedGroups,
		Messages:      messages,
	}), nil
}

func (h *Handler) UpdateConversationAction(ctx context.Context, req *connect.Request[apiv1.UpdateConversationActionRequest]) (*connect.Response[apiv1.UpdateConversationActionResponse], error) {
	id := middleware.MustFromContext(ctx)
	if err := h.svc.UpdateAction(ctx, id.UserID, req.Msg.ConversationId, req.Msg.Action, req.Msg.ClearMessages); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.UpdateConversationActionResponse{}), nil
}

func (h *Handler) MarkAsRead(ctx context.Context, req *connect.Request[apiv1.MarkAsReadRequest]) (*connect.Response[apiv1.MarkAsReadResponse], error) {
	id := middleware.MustFromContext(ctx)
	if err := h.svc.MarkAsRead(ctx, id.UserID, req.Msg.ConversationId, req.Msg.UpToMessageId); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.MarkAsReadResponse{}), nil
}
