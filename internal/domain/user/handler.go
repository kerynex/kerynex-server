package user

import (
	"context"

	"connectrpc.com/connect"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	"github.com/kerynex/kerynex-proto/gen/go/api/v1/apiv1connect"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/middleware"
)

// ContactChecker checks contact relationships. Implemented by
// contact.Service; defined here to avoid circular imports.
type ContactChecker interface {
	IsContact(ctx context.Context, userA, userB int32) (bool, error)
}

// Handler implements the UserService Connect RPC handler.
type Handler struct {
	apiv1connect.UnimplementedUserServiceHandler
	svc      *Service
	contacts ContactChecker
}

var _ apiv1connect.UserServiceHandler = (*Handler)(nil)

func NewHandler(svc *Service, contacts ContactChecker) *Handler {
	return &Handler{svc: svc, contacts: contacts}
}

func (h *Handler) GetProfile(ctx context.Context, _ *connect.Request[apiv1.GetProfileRequest]) (*connect.Response[apiv1.GetProfileResponse], error) {
	id := middleware.MustFromContext(ctx)
	u, err := h.svc.GetProfile(ctx, id.UserID)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.GetProfileResponse{
		Profile: u.ToProto(),
	}), nil
}

func (h *Handler) UpdateProfile(ctx context.Context, req *connect.Request[apiv1.UpdateProfileRequest]) (*connect.Response[apiv1.UpdateProfileResponse], error) {
	id := middleware.MustFromContext(ctx)
	msg := req.Msg
	u, err := h.svc.UpdateProfile(ctx, id.UserID, msg.Nickname, msg.Signature, msg.AvatarUrl)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.UpdateProfileResponse{
		Profile: u.ToProto(),
	}), nil
}

func (h *Handler) ListDevices(ctx context.Context, _ *connect.Request[apiv1.ListDevicesRequest]) (*connect.Response[apiv1.ListDevicesResponse], error) {
	id := middleware.MustFromContext(ctx)
	devices, err := h.svc.ListDevices(ctx, id.UserID)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}

	pbDevices := make([]*apiv1.Device, 0, len(devices))
	for _, d := range devices {
		pbDevices = append(pbDevices, d.ToProto(d.DeviceID == id.DeviceID && d.SessionID == id.SessionID))
	}
	return connect.NewResponse(&apiv1.ListDevicesResponse{
		Devices: pbDevices,
	}), nil
}

func (h *Handler) RemoveDevice(ctx context.Context, req *connect.Request[apiv1.RemoveDeviceRequest]) (*connect.Response[apiv1.RemoveDeviceResponse], error) {
	id := middleware.MustFromContext(ctx)
	if err := h.svc.RemoveDevice(ctx, id, req.Msg.DeviceId, req.Msg.SessionId); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.RemoveDeviceResponse{}), nil
}

func (h *Handler) SetUsername(ctx context.Context, req *connect.Request[apiv1.SetUsernameRequest]) (*connect.Response[apiv1.SetUsernameResponse], error) {
	id := middleware.MustFromContext(ctx)
	u, err := h.svc.SetUsername(ctx, id.UserID, req.Msg.Username)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.SetUsernameResponse{
		Profile: u.ToProto(),
	}), nil
}

func (h *Handler) ResolveUsername(ctx context.Context, req *connect.Request[apiv1.ResolveUsernameRequest]) (*connect.Response[apiv1.ResolveUsernameResponse], error) {
	id := middleware.MustFromContext(ctx)
	u, err := h.svc.ResolveUsername(ctx, req.Msg.Username)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	isContact, err := h.contacts.IsContact(ctx, id.UserID, u.ID)
	if err != nil {
		// Non-critical: default to false if contact check fails.
		isContact = false
	}
	return connect.NewResponse(&apiv1.ResolveUsernameResponse{
		User:      u.ToUserInfo(),
		IsContact: isContact,
	}), nil
}

func (h *Handler) BatchGetUserInfo(ctx context.Context, req *connect.Request[apiv1.BatchGetUserInfoRequest]) (*connect.Response[apiv1.BatchGetUserInfoResponse], error) {
	id := middleware.MustFromContext(ctx)
	users, err := h.svc.BatchGetUserInfo(ctx, id.UserID, req.Msg.UserIds)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	m := make(map[int32]*sharedv1.UserInfo, len(users))
	for _, u := range users {
		m[u.ID] = u.ToUserInfo()
	}
	return connect.NewResponse(&apiv1.BatchGetUserInfoResponse{
		Users: m,
	}), nil
}

// ── helpers ──
