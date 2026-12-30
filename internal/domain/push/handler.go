package push

import (
	"context"

	"connectrpc.com/connect"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	"github.com/kerynex/kerynex-proto/gen/go/api/v1/apiv1connect"
	"github.com/kerynex/kerynex-server/internal/middleware"
)

// Handler implements the PushService Connect RPC handler.
type Handler struct {
	apiv1connect.UnimplementedPushServiceHandler
	svc *Service
}

var _ apiv1connect.PushServiceHandler = (*Handler)(nil)

func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

func (h *Handler) RegisterToken(ctx context.Context, req *connect.Request[apiv1.RegisterTokenRequest]) (*connect.Response[apiv1.RegisterTokenResponse], error) {
	id := middleware.MustFromContext(ctx)
	msg := req.Msg
	if err := h.svc.RegisterToken(ctx, id.UserID, msg.DeviceId, id.SessionID, msg.Token, msg.Platform); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.RegisterTokenResponse{}), nil
}

func (h *Handler) UnregisterToken(ctx context.Context, req *connect.Request[apiv1.UnregisterTokenRequest]) (*connect.Response[apiv1.UnregisterTokenResponse], error) {
	id := middleware.MustFromContext(ctx)
	if err := h.svc.UnregisterToken(ctx, id.UserID, req.Msg.DeviceId, id.SessionID); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.UnregisterTokenResponse{}), nil
}
