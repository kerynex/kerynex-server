package agent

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

// Handler implements the api/v1 AgentService (client-facing).
type Handler struct {
	apiv1connect.UnimplementedAgentServiceHandler
	svc   *Service
	users user.Repository
}

var _ apiv1connect.AgentServiceHandler = (*Handler)(nil)

func NewHandler(svc *Service, users user.Repository) *Handler {
	return &Handler{svc: svc, users: users}
}

// ── Discovery ──

func (h *Handler) ListFeaturedAgents(ctx context.Context, req *connect.Request[apiv1.ListFeaturedAgentsRequest]) (*connect.Response[apiv1.ListFeaturedAgentsResponse], error) {
	msg := req.Msg
	limit := int(msg.Limit)

	agents, err := h.svc.ListFeatured(ctx, limit)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}

	// Collect all user IDs (agent + creator).
	userIDs := make([]int32, 0, len(agents)*2)
	for _, a := range agents {
		userIDs = append(userIDs, a.UserID, a.CreatorUserID)
	}
	users, err := h.users.FindByIDs(ctx, userIDs)
	if err != nil {
		kxlog.Warn("failed to find users for featured agents", zap.Error(err))
	}
	userMap := model.UserMap(users)

	items := make([]*sharedv1.AgentInfo, 0, len(agents))
	for _, a := range agents {
		u := userMap[a.UserID]
		if u == nil {
			continue
		}
		var creator *sharedv1.UserInfo
		if cu := userMap[a.CreatorUserID]; cu != nil {
			creator = cu.ToUserInfo()
		}
		items = append(items, a.ToAgentInfo(u, creator))
	}

	return connect.NewResponse(&apiv1.ListFeaturedAgentsResponse{
		Agents: items,
	}), nil
}

func (h *Handler) GetAgentInfo(ctx context.Context, req *connect.Request[apiv1.GetAgentInfoRequest]) (*connect.Response[apiv1.GetAgentInfoResponse], error) {
	a, u, err := h.svc.GetAgentDetail(ctx, req.Msg.AgentUserId)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}

	var creator *sharedv1.UserInfo
	if cu, err := h.users.FindByID(ctx, a.CreatorUserID); err != nil {
		kxlog.Warn("failed to find agent creator", zap.Int32("creator_user_id", a.CreatorUserID), zap.Error(err))
	} else if cu != nil {
		creator = cu.ToUserInfo()
	}

	return connect.NewResponse(&apiv1.GetAgentInfoResponse{
		Agent: a.ToAgentInfo(u, creator),
	}), nil
}

// ── Mini App launch (user_only) ──

func (h *Handler) GetMiniAppLaunchData(ctx context.Context, req *connect.Request[apiv1.GetMiniAppLaunchDataRequest]) (*connect.Response[apiv1.GetMiniAppLaunchDataResponse], error) {
	id := middleware.MustFromContext(ctx)
	msg := req.Msg

	initData, miniAppURL, err := h.svc.GetMiniAppLaunchData(ctx, id.UserID, msg.AgentUserId, msg.ConversationId, msg.StartParam, msg.Platform)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}

	return connect.NewResponse(&apiv1.GetMiniAppLaunchDataResponse{
		InitData:   initData,
		MiniAppUrl: miniAppURL,
	}), nil
}

// ── Developer management (user_only) ──

func (h *Handler) CreateAgent(ctx context.Context, req *connect.Request[apiv1.CreateAgentRequest]) (*connect.Response[apiv1.CreateAgentResponse], error) {
	id := middleware.MustFromContext(ctx)
	msg := req.Msg

	agentUserID, token, secretKey, err := h.svc.CreateAgent(ctx, id.UserID, msg.Username, msg.Name, msg.Signature)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}

	// Load the created agent profile and user to build the response.
	a, u, err := h.svc.GetMyAgent(ctx, id.UserID, agentUserID)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}

	return connect.NewResponse(&apiv1.CreateAgentResponse{
		Profile:   a.ToAgentProfile(u, a.ParseCommands()),
		Token:     token,
		SecretKey: secretKey,
	}), nil
}

func (h *Handler) ListMyAgents(ctx context.Context, _ *connect.Request[apiv1.ListMyAgentsRequest]) (*connect.Response[apiv1.ListMyAgentsResponse], error) {
	id := middleware.MustFromContext(ctx)

	agents, err := h.svc.ListMyAgents(ctx, id.UserID)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}

	// Batch load user info for all agents.
	userIDs := make([]int32, 0, len(agents))
	for _, a := range agents {
		userIDs = append(userIDs, a.UserID)
	}
	users, err := h.users.FindByIDs(ctx, userIDs)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	userMap := model.UserMap(users)

	items := make([]*sharedv1.AgentProfile, 0, len(agents))
	for _, a := range agents {
		u := userMap[a.UserID]
		if u == nil {
			continue
		}
		items = append(items, a.ToAgentProfile(u, a.ParseCommands()))
	}

	return connect.NewResponse(&apiv1.ListMyAgentsResponse{
		Agents: items,
	}), nil
}

func (h *Handler) GetMyAgent(ctx context.Context, req *connect.Request[apiv1.GetMyAgentRequest]) (*connect.Response[apiv1.GetMyAgentResponse], error) {
	id := middleware.MustFromContext(ctx)

	a, u, err := h.svc.GetMyAgent(ctx, id.UserID, req.Msg.AgentUserId)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}

	return connect.NewResponse(&apiv1.GetMyAgentResponse{
		Profile: a.ToAgentProfile(u, a.ParseCommands()),
	}), nil
}

func (h *Handler) SetAgentConfig(ctx context.Context, req *connect.Request[apiv1.SetAgentConfigRequest]) (*connect.Response[apiv1.SetAgentConfigResponse], error) {
	id := middleware.MustFromContext(ctx)
	msg := req.Msg

	// Update visibility, ip_whitelist, commands if provided.
	var vis *sharedv1.AgentVisibility
	if msg.Visibility != nil {
		v := *msg.Visibility
		vis = &v
	}
	var commands []*sharedv1.AgentCommandInfo
	hasCommands := msg.Commands != nil
	if hasCommands {
		commands = msg.Commands.Items
	}
	if err := h.svc.UpdateMyAgent(ctx, id.UserID, msg.AgentUserId, nil, nil, nil, vis, msg.IpWhitelist, commands, hasCommands); err != nil {
		return nil, kxerr.ToConnect(err)
	}

	// Update delivery config if delivery_mode is provided.
	if msg.DeliveryMode != nil {
		cfg := DeliveryConfig{}
		switch *msg.DeliveryMode {
		case sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBHOOK:
			webhookURL := ""
			if msg.WebhookUrl != nil {
				webhookURL = *msg.WebhookUrl
			}
			cfg.Webhook = &WebhookConfig{URL: webhookURL}
		case sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBSOCKET:
			cfg.Websocket = &WebSocketConfig{}
		default:
			cfg.None = &NoDeliveryConfig{}
		}
		if _, err := h.svc.SetAgentDeliveryConfig(ctx, id.UserID, msg.AgentUserId, cfg); err != nil {
			return nil, kxerr.ToConnect(err)
		}
	}

	return connect.NewResponse(&apiv1.SetAgentConfigResponse{}), nil
}

func (h *Handler) DeleteMyAgent(ctx context.Context, req *connect.Request[apiv1.DeleteMyAgentRequest]) (*connect.Response[apiv1.DeleteMyAgentResponse], error) {
	id := middleware.MustFromContext(ctx)

	if err := h.svc.DeleteMyAgent(ctx, id.UserID, req.Msg.AgentUserId); err != nil {
		return nil, kxerr.ToConnect(err)
	}

	return connect.NewResponse(&apiv1.DeleteMyAgentResponse{}), nil
}

func (h *Handler) RegenerateAgentToken(ctx context.Context, req *connect.Request[apiv1.RegenerateAgentTokenRequest]) (*connect.Response[apiv1.RegenerateAgentTokenResponse], error) {
	id := middleware.MustFromContext(ctx)

	token, err := h.svc.RegenerateAgentToken(ctx, id.UserID, req.Msg.AgentUserId)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}

	return connect.NewResponse(&apiv1.RegenerateAgentTokenResponse{
		Token: token,
	}), nil
}

func (h *Handler) RegenerateAgentSecretKey(ctx context.Context, req *connect.Request[apiv1.RegenerateAgentSecretKeyRequest]) (*connect.Response[apiv1.RegenerateAgentSecretKeyResponse], error) {
	id := middleware.MustFromContext(ctx)

	secretKey, err := h.svc.RegenerateAgentSecretKey(ctx, id.UserID, req.Msg.AgentUserId)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}

	return connect.NewResponse(&apiv1.RegenerateAgentSecretKeyResponse{
		SecretKey: secretKey,
	}), nil
}

func (h *Handler) SetAgentMiniApp(ctx context.Context, req *connect.Request[apiv1.SetAgentMiniAppRequest]) (*connect.Response[apiv1.SetAgentMiniAppResponse], error) {
	id := middleware.MustFromContext(ctx)
	msg := req.Msg

	if err := h.svc.SetAgentMiniApp(ctx, id.UserID, msg.AgentUserId, msg.Enabled, msg.Url, msg.AllowedOrigins, int16(msg.Permissions)); err != nil { //nolint:gosec
		return nil, kxerr.ToConnect(err)
	}

	return connect.NewResponse(&apiv1.SetAgentMiniAppResponse{}), nil
}

func (h *Handler) UpdateAgentSelfConfig(ctx context.Context, req *connect.Request[apiv1.UpdateAgentSelfConfigRequest]) (*connect.Response[apiv1.UpdateAgentSelfConfigResponse], error) {
	id := middleware.MustFromContext(ctx)
	msg := req.Msg

	var commands []*sharedv1.AgentCommandInfo
	hasCommands := msg.Commands != nil
	if hasCommands {
		commands = msg.Commands.Items
	}

	var cfg *DeliveryConfig
	if msg.DeliveryMode != nil {
		c := DeliveryConfig{}
		switch *msg.DeliveryMode {
		case sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBHOOK:
			webhookURL := ""
			if msg.WebhookUrl != nil {
				webhookURL = *msg.WebhookUrl
			}
			c.Webhook = &WebhookConfig{URL: webhookURL}
		case sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBSOCKET:
			c.Websocket = &WebSocketConfig{}
		default:
			c.None = &NoDeliveryConfig{}
		}
		cfg = &c
	}

	if err := h.svc.UpdateAgentSelfConfig(ctx, id.UserID, commands, hasCommands, cfg); err != nil {
		return nil, kxerr.ToConnect(err)
	}

	return connect.NewResponse(&apiv1.UpdateAgentSelfConfigResponse{}), nil
}
