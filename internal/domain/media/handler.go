package media

import (
	"context"

	"connectrpc.com/connect"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	"github.com/kerynex/kerynex-proto/gen/go/api/v1/apiv1connect"
	"github.com/kerynex/kerynex-server/internal/middleware"
)

// Handler implements the MediaService Connect RPC handler.
type Handler struct {
	apiv1connect.UnimplementedMediaServiceHandler
	svc *Service
}

var _ apiv1connect.MediaServiceHandler = (*Handler)(nil)

func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

func (h *Handler) CompleteUpload(ctx context.Context, req *connect.Request[apiv1.CompleteUploadRequest]) (*connect.Response[apiv1.CompleteUploadResponse], error) {
	id := middleware.MustFromContext(ctx)
	f, err := h.svc.CompleteUpload(ctx, id.UserID, req.Msg.SessionId)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.CompleteUploadResponse{
		File: f.ToMediaFileInfo(),
	}), nil
}

func (h *Handler) GetDownloadURL(ctx context.Context, req *connect.Request[apiv1.GetDownloadURLRequest]) (*connect.Response[apiv1.GetDownloadURLResponse], error) {
	msg := req.Msg
	downloadURL, expiresAt, err := h.svc.GetDownloadURL(ctx, middleware.MustFromContext(ctx).UserID, msg.FileId)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.GetDownloadURLResponse{
		Url:       downloadURL,
		ExpiresAt: expiresAt,
	}), nil
}

func (h *Handler) PrepareUpload(ctx context.Context, req *connect.Request[apiv1.PrepareUploadRequest]) (*connect.Response[apiv1.PrepareUploadResponse], error) {
	target, err := h.svc.PrepareUpload(ctx, middleware.MustFromContext(ctx).UserID, req.Msg)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(target), nil
}
