package contact

import (
	"context"
	"github.com/kerynex/kerynex-x/kxlog"

	"connectrpc.com/connect"
	"github.com/kerynex/kerynex-server/internal/domain/user"
	"github.com/kerynex/kerynex-server/internal/middleware"
	"github.com/kerynex/kerynex-server/internal/model"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	"github.com/kerynex/kerynex-proto/gen/go/api/v1/apiv1connect"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"go.uber.org/zap"
)

// Handler implements the ContactService Connect RPC handler.
type Handler struct {
	apiv1connect.UnimplementedContactServiceHandler
	svc   *Service
	users user.Repository
}

var _ apiv1connect.ContactServiceHandler = (*Handler)(nil)

func NewHandler(svc *Service, users user.Repository) *Handler {
	return &Handler{svc: svc, users: users}
}

func (h *Handler) SendFriendRequest(ctx context.Context, req *connect.Request[apiv1.SendFriendRequestRequest]) (*connect.Response[apiv1.SendFriendRequestResponse], error) {
	id := middleware.MustFromContext(ctx)
	requestID, err := h.svc.SendFriendRequest(ctx, id.UserID, req.Msg.TargetUserId, req.Msg.Message)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.SendFriendRequestResponse{
		RequestId: requestID,
	}), nil
}

func (h *Handler) ListPendingRequests(ctx context.Context, req *connect.Request[apiv1.ListPendingRequestsRequest]) (*connect.Response[apiv1.ListPendingRequestsResponse], error) {
	id := middleware.MustFromContext(ctx)
	msg := req.Msg
	limit := int(msg.Limit)

	reqs, hasMore, err := h.svc.ListPendingRequests(ctx, id.UserID, msg.BeforeTime, limit)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}

	userIDs := make([]int32, 0, len(reqs))
	for _, r := range reqs {
		userIDs = append(userIDs, r.FromUserID)
	}
	users, err := h.users.FindByIDs(ctx, userIDs)
	if err != nil {
		kxlog.Warn("failed to find users for pending requests", zap.Error(err))
	}

	items := make([]*sharedv1.PendingRequestItem, 0, len(reqs))
	for _, r := range reqs {
		items = append(items, &sharedv1.PendingRequestItem{
			RequestId:  r.ID,
			FromUserId: r.FromUserID,
			ToUserId:   r.ToUserID,
			Message:    r.Message,
			CreatedAt:  r.CreatedAt,
		})
	}

	var userInfos []*sharedv1.UserInfo
	for _, u := range users {
		userInfos = append(userInfos, u.ToUserInfo())
	}

	return connect.NewResponse(&apiv1.ListPendingRequestsResponse{
		Items:   items,
		HasMore: hasMore,
		Users:   userInfos,
	}), nil
}

func (h *Handler) AcceptFriendRequest(ctx context.Context, req *connect.Request[apiv1.AcceptFriendRequestRequest]) (*connect.Response[apiv1.AcceptFriendRequestResponse], error) {
	id := middleware.MustFromContext(ctx)
	if err := h.svc.AcceptFriendRequest(ctx, id.UserID, req.Msg.RequestId); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.AcceptFriendRequestResponse{}), nil
}

func (h *Handler) RejectFriendRequest(ctx context.Context, req *connect.Request[apiv1.RejectFriendRequestRequest]) (*connect.Response[apiv1.RejectFriendRequestResponse], error) {
	id := middleware.MustFromContext(ctx)
	if err := h.svc.RejectFriendRequest(ctx, id.UserID, req.Msg.RequestId); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.RejectFriendRequestResponse{}), nil
}

func (h *Handler) AddContact(ctx context.Context, req *connect.Request[apiv1.AddContactRequest]) (*connect.Response[apiv1.AddContactResponse], error) {
	id := middleware.MustFromContext(ctx)
	if err := h.svc.AddContact(ctx, id.UserID, req.Msg.TargetUserId); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.AddContactResponse{}), nil
}

func (h *Handler) ListContacts(ctx context.Context, req *connect.Request[apiv1.ListContactsRequest]) (*connect.Response[apiv1.ListContactsResponse], error) {
	id := middleware.MustFromContext(ctx)
	msg := req.Msg
	limit := int(msg.Limit)

	contacts, total, hasMore, err := h.svc.ListContacts(ctx, id.UserID, msg.AfterId, limit)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}

	userIDs := make([]int32, 0, len(contacts))
	for _, c := range contacts {
		userIDs = append(userIDs, c.ContactUserID)
	}
	users, err := h.users.FindByIDs(ctx, userIDs)
	if err != nil {
		kxlog.Warn("failed to find users for contacts", zap.Error(err))
	}
	userMap := model.UserMap(users)

	items := make([]*sharedv1.ContactItem, 0, len(contacts))
	for _, c := range contacts {
		items = append(items, c.ToContactItem(userMap[c.ContactUserID]))
	}

	return connect.NewResponse(&apiv1.ListContactsResponse{
		Contacts:      items,
		TotalContacts: total,
		HasMore:       hasMore,
	}), nil
}

func (h *Handler) DeleteContact(ctx context.Context, req *connect.Request[apiv1.DeleteContactRequest]) (*connect.Response[apiv1.DeleteContactResponse], error) {
	id := middleware.MustFromContext(ctx)
	if err := h.svc.DeleteContact(ctx, id.UserID, req.Msg.ContactUserId); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.DeleteContactResponse{}), nil
}

func (h *Handler) UpdateContactAlias(ctx context.Context, req *connect.Request[apiv1.UpdateContactAliasRequest]) (*connect.Response[apiv1.UpdateContactAliasResponse], error) {
	id := middleware.MustFromContext(ctx)
	if err := h.svc.UpdateContactAlias(ctx, id.UserID, req.Msg.ContactUserId, req.Msg.Alias); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.UpdateContactAliasResponse{}), nil
}

func (h *Handler) SearchUsers(ctx context.Context, req *connect.Request[apiv1.SearchUsersRequest]) (*connect.Response[apiv1.SearchUsersResponse], error) {
	id := middleware.MustFromContext(ctx)
	msg := req.Msg

	items, err := h.svc.SearchUsers(ctx, id.UserID, msg.Query, msg.AccountType)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}

	pbItems := make([]*sharedv1.UserInfo, 0, len(items))
	for _, item := range items {
		pbItems = append(pbItems, item.ToUserInfo())
	}

	return connect.NewResponse(&apiv1.SearchUsersResponse{
		Items: pbItems,
	}), nil
}

func (h *Handler) BlockUser(ctx context.Context, req *connect.Request[apiv1.BlockUserRequest]) (*connect.Response[apiv1.BlockUserResponse], error) {
	id := middleware.MustFromContext(ctx)
	if err := h.svc.BlockUser(ctx, id.UserID, req.Msg.TargetUserId); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.BlockUserResponse{}), nil
}

func (h *Handler) UnblockUser(ctx context.Context, req *connect.Request[apiv1.UnblockUserRequest]) (*connect.Response[apiv1.UnblockUserResponse], error) {
	id := middleware.MustFromContext(ctx)
	if err := h.svc.UnblockUser(ctx, id.UserID, req.Msg.TargetUserId); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.UnblockUserResponse{}), nil
}

func (h *Handler) ListBlocked(ctx context.Context, _ *connect.Request[apiv1.ListBlockedRequest]) (*connect.Response[apiv1.ListBlockedResponse], error) {
	id := middleware.MustFromContext(ctx)
	blocked, err := h.svc.ListBlocked(ctx, id.UserID)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}

	userIDs := make([]int32, 0, len(blocked))
	for _, b := range blocked {
		userIDs = append(userIDs, b.BlockedUserID)
	}
	users, err := h.users.FindByIDs(ctx, userIDs)
	if err != nil {
		kxlog.Warn("failed to find users for blocked list", zap.Error(err))
	}
	userMap := model.UserMap(users)

	items := make([]*apiv1.BlockedUserItem, 0, len(blocked))
	for _, b := range blocked {
		var info *sharedv1.UserInfo
		if u := userMap[b.BlockedUserID]; u != nil {
			info = u.ToUserInfo()
		}
		items = append(items, &apiv1.BlockedUserItem{
			User:      info,
			BlockedAt: b.BlockedAt,
		})
	}

	return connect.NewResponse(&apiv1.ListBlockedResponse{
		Blocked: items,
	}), nil
}
