// Package sync implements the SyncService and Sync process consumers.
package sync

import (
	"context"

	"connectrpc.com/connect"
	"github.com/kerynex/kerynex-server/internal/middleware"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	"github.com/kerynex/kerynex-proto/gen/go/api/v1/apiv1connect"
)

// Handler implements the SyncService Connect RPC handler.
type Handler struct {
	apiv1connect.UnimplementedSyncServiceHandler
	svc *SyncService
}

// NewHandler creates a new sync handler.
func NewHandler(svc *SyncService) *Handler {
	return &Handler{svc: svc}
}

func (h *Handler) GetDifference(ctx context.Context, req *connect.Request[apiv1.GetDifferenceRequest]) (*connect.Response[apiv1.GetDifferenceResponse], error) {
	id := middleware.MustFromContext(ctx)
	updates, newSN, hasMore, tooLong, err := h.svc.GetDifference(ctx, id.UserID, req.Msg.Sn)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.GetDifferenceResponse{
		Updates:       updates,
		Sn:            newSN,
		HasMore:       hasMore,
		UpdateTooLong: tooLong,
	}), nil
}

func (h *Handler) GetCurrentState(ctx context.Context, _ *connect.Request[apiv1.GetCurrentStateRequest]) (*connect.Response[apiv1.GetCurrentStateResponse], error) {
	id := middleware.MustFromContext(ctx)
	state, err := h.svc.GetCurrentState(ctx, id.UserID)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.GetCurrentStateResponse{State: state}), nil
}
