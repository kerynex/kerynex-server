package auth

import (
	"context"

	"connectrpc.com/connect"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	"github.com/kerynex/kerynex-proto/gen/go/api/v1/apiv1connect"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-server/internal/middleware"
	"github.com/kerynex/kerynex-server/internal/model"
)

// Handler implements the AuthService Connect RPC handler.
type Handler struct {
	apiv1connect.UnimplementedAuthServiceHandler
	svc       *Service
	clientCfg config.ClientConfig
}

var _ apiv1connect.AuthServiceHandler = (*Handler)(nil)

// NewHandler creates a new AuthService handler.
func NewHandler(svc *Service, clientCfg config.ClientConfig) *Handler {
	return &Handler{svc: svc, clientCfg: clientCfg}
}

func (h *Handler) checkLoginMethod(identityType apiv1.IdentityType) error {
	switch identityType {
	case apiv1.IdentityType_IDENTITY_TYPE_UNSPECIFIED:
		return kxerr.ErrLoginMethodNotAllowed
	case apiv1.IdentityType_IDENTITY_TYPE_EMAIL:
		if !h.clientCfg.EmailLoginEnabled() {
			return kxerr.ErrLoginMethodNotAllowed
		}
	case apiv1.IdentityType_IDENTITY_TYPE_PHONE:
		if !h.clientCfg.PhoneLoginEnabled() {
			return kxerr.ErrLoginMethodNotAllowed
		}
	}
	return nil
}

func (h *Handler) RequestVerifyCode(ctx context.Context, req *connect.Request[apiv1.RequestVerifyCodeRequest]) (*connect.Response[apiv1.RequestVerifyCodeResponse], error) {
	msg := req.Msg

	if err := h.checkLoginMethod(msg.IdentityType); err != nil {
		return nil, kxerr.ToConnect(err)
	}

	token, expiresIn, err := h.svc.RequestVerifyCode(ctx, msg.IdentityType, msg.IdentityValue)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}

	return connect.NewResponse(&apiv1.RequestVerifyCodeResponse{
		VerifyToken: token,
		ExpiresIn:   expiresIn,
	}), nil
}

func (h *Handler) VerifyCode(ctx context.Context, req *connect.Request[apiv1.VerifyCodeRequest]) (*connect.Response[apiv1.VerifyCodeResponse], error) {
	msg := req.Msg

	device := model.DeviceSessionFromInput(msg.DeviceInfo)
	device.LoginIP = middleware.ClientIPFromContext(ctx)

	pair, err := h.svc.VerifyCode(ctx, msg.VerifyToken, msg.Code, device)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}

	resp := &apiv1.VerifyCodeResponse{
		UserId:       pair.UserID,
		DeviceId:     pair.DeviceID,
		IsNewUser:    pair.IsNewUser,
		AccessToken:  pair.AccessToken,
		RefreshToken: pair.RefreshToken,
		ExpiresIn:    pair.ExpiresIn,
	}
	if pair.User != nil {
		resp.User = pair.User.ToProto()
	}
	return connect.NewResponse(resp), nil
}

func (h *Handler) LoginPassword(ctx context.Context, req *connect.Request[apiv1.LoginPasswordRequest]) (*connect.Response[apiv1.LoginPasswordResponse], error) {
	msg := req.Msg

	if err := h.checkLoginMethod(msg.IdentityType); err != nil {
		return nil, kxerr.ToConnect(err)
	}

	device := model.DeviceSessionFromInput(msg.DeviceInfo)
	device.LoginIP = middleware.ClientIPFromContext(ctx)

	pair, err := h.svc.LoginByPassword(ctx, msg.IdentityType, msg.IdentityValue, msg.Password, device)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}

	return connect.NewResponse(&apiv1.LoginPasswordResponse{
		UserId:       pair.UserID,
		DeviceId:     pair.DeviceID,
		AccessToken:  pair.AccessToken,
		RefreshToken: pair.RefreshToken,
		ExpiresIn:    pair.ExpiresIn,
		User:         pair.User.ToProto(),
	}), nil
}

func (h *Handler) RefreshToken(ctx context.Context, req *connect.Request[apiv1.RefreshTokenRequest]) (*connect.Response[apiv1.RefreshTokenResponse], error) {
	pair, err := h.svc.RefreshTokens(ctx, req.Msg.RefreshToken)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}

	return connect.NewResponse(&apiv1.RefreshTokenResponse{
		AccessToken:  pair.AccessToken,
		ExpiresIn:    pair.ExpiresIn,
		RefreshToken: pair.RefreshToken,
	}), nil
}

func (h *Handler) Logout(ctx context.Context, _ *connect.Request[apiv1.LogoutRequest]) (*connect.Response[apiv1.LogoutResponse], error) {
	identity := middleware.MustFromContext(ctx)
	if err := h.svc.Logout(ctx, identity); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.LogoutResponse{}), nil
}

func (h *Handler) LogoutAll(ctx context.Context, _ *connect.Request[apiv1.LogoutAllRequest]) (*connect.Response[apiv1.LogoutAllResponse], error) {
	identity := middleware.MustFromContext(ctx)
	if err := h.svc.LogoutAll(ctx, identity); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.LogoutAllResponse{}), nil
}

func (h *Handler) SetupPassword(ctx context.Context, req *connect.Request[apiv1.SetupPasswordRequest]) (*connect.Response[apiv1.SetupPasswordResponse], error) {
	identity := middleware.MustFromContext(ctx)
	if err := h.svc.SetupPassword(ctx, identity, req.Msg.NewPassword); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.SetupPasswordResponse{}), nil
}

func (h *Handler) ChangePassword(ctx context.Context, req *connect.Request[apiv1.ChangePasswordRequest]) (*connect.Response[apiv1.ChangePasswordResponse], error) {
	msg := req.Msg

	identity := middleware.MustFromContext(ctx)
	if err := h.svc.ChangePassword(ctx, identity, msg.OldPassword, msg.NewPassword); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.ChangePasswordResponse{}), nil
}

func (h *Handler) ResetPasswordRequest(ctx context.Context, req *connect.Request[apiv1.ResetPasswordRequestRequest]) (*connect.Response[apiv1.ResetPasswordRequestResponse], error) {
	msg := req.Msg

	if err := h.checkLoginMethod(msg.IdentityType); err != nil {
		return nil, kxerr.ToConnect(err)
	}

	token, expiresIn, err := h.svc.ResetPasswordRequest(ctx, msg.IdentityType, msg.IdentityValue)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}

	return connect.NewResponse(&apiv1.ResetPasswordRequestResponse{
		VerifyToken: token,
		ExpiresIn:   expiresIn,
	}), nil
}

func (h *Handler) ResetPasswordVerify(ctx context.Context, req *connect.Request[apiv1.ResetPasswordVerifyRequest]) (*connect.Response[apiv1.ResetPasswordVerifyResponse], error) {
	msg := req.Msg

	resetToken, expiresIn, err := h.svc.ResetPasswordVerify(ctx, msg.VerifyToken, msg.Code)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}

	return connect.NewResponse(&apiv1.ResetPasswordVerifyResponse{
		ResetToken: resetToken,
		ExpiresIn:  expiresIn,
	}), nil
}

func (h *Handler) ResetPasswordConfirm(ctx context.Context, req *connect.Request[apiv1.ResetPasswordConfirmRequest]) (*connect.Response[apiv1.ResetPasswordConfirmResponse], error) {
	msg := req.Msg

	if err := h.svc.ResetPasswordConfirm(ctx, msg.ResetToken, msg.NewPassword); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&apiv1.ResetPasswordConfirmResponse{}), nil
}

func (h *Handler) GetClientConfig(_ context.Context, _ *connect.Request[apiv1.GetClientConfigRequest]) (*connect.Response[apiv1.GetClientConfigResponse], error) {
	r := h.clientCfg.ReactionSettings()
	return connect.NewResponse(&apiv1.GetClientConfigResponse{
		Reactions: &sharedv1.ReactionConfig{Enabled: r.Enabled, Emojis: r.Emojis, MaxPerUser: r.MaxPerUser},
		Gateway: &apiv1.GatewayEndpoints{
			WsUrl: h.clientCfg.GatewayWSURL,
		},
		Login: &apiv1.LoginConfig{
			EmailEnabled: h.clientCfg.EmailLoginEnabled(),
			PhoneEnabled: h.clientCfg.PhoneLoginEnabled(),
		},
	}), nil
}

// ── helpers ──
