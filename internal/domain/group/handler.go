package group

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

// Handler implements the GroupService Connect RPC handler.
type Handler struct {
	apiv1connect.UnimplementedGroupServiceHandler
	svc   *Service
	users user.Repository
}

var _ apiv1connect.GroupServiceHandler = (*Handler)(nil)

func NewHandler(svc *Service, users user.Repository) *Handler {
	return &Handler{svc: svc, users: users}
}

func (h *Handler) CreateGroup(ctx context.Context, req *connect.Request[apiv1.CreateGroupRequest]) (*connect.Response[apiv1.CreateGroupResponse], error) {
	id := middleware.MustFromContext(ctx)
	msg := req.Msg
	g, err := h.svc.CreateGroup(ctx, id.UserID, msg.Name, msg.AvatarUrl, msg.Description, msg.MemberIds)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.CreateGroupResponse{
		Group: g.ToGroupInfo(),
	}), nil
}

func (h *Handler) DissolveGroup(ctx context.Context, req *connect.Request[apiv1.DissolveGroupRequest]) (*connect.Response[apiv1.DissolveGroupResponse], error) {
	id := middleware.MustFromContext(ctx)
	if err := h.svc.DissolveGroup(ctx, req.Msg.GroupId, id.UserID); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.DissolveGroupResponse{}), nil
}

func (h *Handler) UpdateGroupName(ctx context.Context, req *connect.Request[apiv1.UpdateGroupNameRequest]) (*connect.Response[apiv1.UpdateGroupNameResponse], error) {
	id := middleware.MustFromContext(ctx)
	if err := h.svc.UpdateGroupName(ctx, req.Msg.GroupId, id.UserID, req.Msg.Name); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.UpdateGroupNameResponse{}), nil
}

func (h *Handler) UpdateGroupAvatar(ctx context.Context, req *connect.Request[apiv1.UpdateGroupAvatarRequest]) (*connect.Response[apiv1.UpdateGroupAvatarResponse], error) {
	id := middleware.MustFromContext(ctx)
	if err := h.svc.UpdateGroupAvatar(ctx, req.Msg.GroupId, id.UserID, req.Msg.AvatarUrl); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.UpdateGroupAvatarResponse{}), nil
}

func (h *Handler) UpdateGroupDescription(ctx context.Context, req *connect.Request[apiv1.UpdateGroupDescriptionRequest]) (*connect.Response[apiv1.UpdateGroupDescriptionResponse], error) {
	id := middleware.MustFromContext(ctx)
	if err := h.svc.UpdateGroupDescription(ctx, req.Msg.GroupId, id.UserID, req.Msg.Description); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.UpdateGroupDescriptionResponse{}), nil
}

func (h *Handler) InviteMembers(ctx context.Context, req *connect.Request[apiv1.InviteMembersRequest]) (*connect.Response[apiv1.InviteMembersResponse], error) {
	id := middleware.MustFromContext(ctx)
	if err := h.svc.InviteMembers(ctx, req.Msg.GroupId, id.UserID, req.Msg.MemberIds); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.InviteMembersResponse{}), nil
}

func (h *Handler) RemoveMember(ctx context.Context, req *connect.Request[apiv1.RemoveMemberRequest]) (*connect.Response[apiv1.RemoveMemberResponse], error) {
	id := middleware.MustFromContext(ctx)
	if err := h.svc.RemoveMember(ctx, req.Msg.GroupId, id.UserID, req.Msg.TargetId); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.RemoveMemberResponse{}), nil
}

func (h *Handler) LeaveGroup(ctx context.Context, req *connect.Request[apiv1.LeaveGroupRequest]) (*connect.Response[apiv1.LeaveGroupResponse], error) {
	id := middleware.MustFromContext(ctx)
	if err := h.svc.LeaveGroup(ctx, req.Msg.GroupId, id.UserID); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.LeaveGroupResponse{}), nil
}

func (h *Handler) GetGroupInfo(ctx context.Context, req *connect.Request[apiv1.GetGroupInfoRequest]) (*connect.Response[apiv1.GetGroupInfoResponse], error) {
	id := middleware.MustFromContext(ctx)
	g, members, err := h.svc.GetGroupInfo(ctx, req.Msg.GroupId, id.UserID)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}

	pbMembers := model.BuildMemberInfoList(members)

	// Build users list from member user IDs.
	userIDs := make([]int32, 0, len(members))
	for _, m := range members {
		userIDs = append(userIDs, m.UserID)
	}
	users, err := h.users.FindByIDs(ctx, userIDs)
	if err != nil {
		kxlog.Warn("failed to find users for group members", zap.Int32("group_id", g.ID), zap.Error(err))
	}
	pbUsers := make([]*sharedv1.UserInfo, 0, len(users))
	for _, u := range users {
		pbUsers = append(pbUsers, u.ToUserInfo())
	}

	return connect.NewResponse(&apiv1.GetGroupInfoResponse{
		Group:   g.ToGroupInfo(),
		Members: pbMembers,
		Users:   pbUsers,
	}), nil
}

func (h *Handler) ListGroups(ctx context.Context, req *connect.Request[apiv1.ListGroupsRequest]) (*connect.Response[apiv1.ListGroupsResponse], error) {
	id := middleware.MustFromContext(ctx)
	msg := req.Msg
	groups, hasMore, err := h.svc.ListGroups(ctx, id.UserID, msg.AfterId, int(msg.Limit))
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}

	pbGroups := make([]*sharedv1.GroupInfo, 0, len(groups))
	for _, g := range groups {
		pbGroups = append(pbGroups, g.ToGroupInfo())
	}
	return connect.NewResponse(&apiv1.ListGroupsResponse{
		Groups:  pbGroups,
		HasMore: hasMore,
	}), nil
}
