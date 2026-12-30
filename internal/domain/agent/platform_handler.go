package agent

import (
	"context"

	"github.com/kerynex/kerynex-server/internal/domain/user"
	"github.com/kerynex/kerynex-server/internal/model"
	agentplatformv1 "github.com/kerynex/kerynex-server/pkg/proto/interservice/agent/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
)

// PlatformHandler implements the interservice AgentPlatformService gRPC handler.
type PlatformHandler struct {
	agentplatformv1.UnimplementedAgentPlatformServiceServer
	svc   *Service
	users user.Repository
}

// NewPlatformHandler creates a new AgentPlatformService handler.
func NewPlatformHandler(svc *Service, users user.Repository) *PlatformHandler {
	return &PlatformHandler{svc: svc, users: users}
}

func (h *PlatformHandler) CreateAgent(ctx context.Context, req *agentplatformv1.CreateAgentRequest) (*agentplatformv1.CreateAgentResponse, error) {
	agentUserID, token, secretKey, err := h.svc.CreateAgent(ctx, req.ActingUserId, req.Username, req.Name, req.Signature)
	if err != nil {
		return nil, err
	}

	// Load the created agent profile and user to build the response.
	a, u, err := h.svc.GetMyAgent(ctx, req.ActingUserId, agentUserID)
	if err != nil {
		return nil, err
	}

	return &agentplatformv1.CreateAgentResponse{
		Profile:   a.ToAgentProfile(u, a.ParseCommands()),
		Token:     token,
		SecretKey: secretKey,
	}, nil
}

func (h *PlatformHandler) ListMyAgents(ctx context.Context, req *agentplatformv1.ListMyAgentsRequest) (*agentplatformv1.ListMyAgentsResponse, error) {
	agents, err := h.svc.ListMyAgents(ctx, req.ActingUserId)
	if err != nil {
		return nil, err
	}

	// Batch load user info for all agents.
	userIDs := make([]int32, 0, len(agents))
	for _, a := range agents {
		userIDs = append(userIDs, a.UserID)
	}
	users, err := h.users.FindByIDs(ctx, userIDs)
	if err != nil {
		return nil, err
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
	return &agentplatformv1.ListMyAgentsResponse{Agents: items}, nil
}

func (h *PlatformHandler) GetAgentForAgent(ctx context.Context, req *agentplatformv1.GetAgentForAgentRequest) (*agentplatformv1.GetAgentForAgentResponse, error) {
	a, u, err := h.svc.GetAgentByUsername(ctx, req.ActingUserId, req.AgentUsername)
	if err != nil {
		return nil, err
	}
	return &agentplatformv1.GetAgentForAgentResponse{
		Profile: a.ToAgentProfile(u, a.ParseCommands()),
	}, nil
}

func (h *PlatformHandler) UpdateProfileForAgent(ctx context.Context, req *agentplatformv1.UpdateProfileForAgentRequest) (*agentplatformv1.UpdateProfileForAgentResponse, error) {
	a, err := h.svc.requireAgentByUsername(ctx, req.ActingUserId, req.AgentUsername)
	if err != nil {
		return nil, err
	}
	if err := h.svc.UpdateAgent(ctx, a.UserID, req.Name, req.AvatarUrl, nil, nil, nil, false); err != nil {
		return nil, err
	}
	// Update signature via user repository if provided.
	if req.Signature != nil {
		if err := h.users.UpdateProfile(ctx, a.UserID, nil, req.Signature, nil); err != nil {
			return nil, err
		}
	}
	return &agentplatformv1.UpdateProfileForAgentResponse{}, nil
}

func (h *PlatformHandler) SetAgentConfigForAgent(ctx context.Context, req *agentplatformv1.SetAgentConfigForAgentRequest) (*agentplatformv1.SetAgentConfigForAgentResponse, error) {
	a, err := h.svc.requireAgentByUsername(ctx, req.ActingUserId, req.AgentUsername)
	if err != nil {
		return nil, err
	}

	// Update visibility, ip_whitelist, commands if provided.
	var vis *sharedv1.AgentVisibility
	if req.Visibility != nil {
		v := *req.Visibility
		vis = &v
	}
	var commands []*sharedv1.AgentCommandInfo
	hasCommands := req.Commands != nil
	if hasCommands {
		commands = req.Commands.Items
	}
	if err := h.svc.UpdateAgent(ctx, a.UserID, nil, nil, vis, req.IpWhitelist, commands, hasCommands); err != nil {
		return nil, err
	}

	// Update delivery config if delivery_mode is provided.
	if req.DeliveryMode != nil {
		cfg := DeliveryConfig{}
		switch *req.DeliveryMode {
		case sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBHOOK:
			webhookURL := ""
			if req.WebhookUrl != nil {
				webhookURL = *req.WebhookUrl
			}
			cfg.Webhook = &WebhookConfig{URL: webhookURL}
		case sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBSOCKET:
			cfg.Websocket = &WebSocketConfig{}
		default:
			cfg.None = &NoDeliveryConfig{}
		}
		if _, err := h.svc.SetDeliveryConfig(ctx, a.UserID, cfg); err != nil {
			return nil, err
		}
	}

	return &agentplatformv1.SetAgentConfigForAgentResponse{}, nil
}

func (h *PlatformHandler) DeleteAgentForAgent(ctx context.Context, req *agentplatformv1.DeleteAgentForAgentRequest) (*agentplatformv1.DeleteAgentForAgentResponse, error) {
	if err := h.svc.DeleteAgentByUsername(ctx, req.ActingUserId, req.AgentUsername); err != nil {
		return nil, err
	}
	return &agentplatformv1.DeleteAgentForAgentResponse{}, nil
}

func (h *PlatformHandler) RegenerateToken(ctx context.Context, req *agentplatformv1.RegenerateTokenRequest) (*agentplatformv1.RegenerateTokenResponse, error) {
	token, err := h.svc.RegenerateTokenByUsername(ctx, req.ActingUserId, req.AgentUsername)
	if err != nil {
		return nil, err
	}
	return &agentplatformv1.RegenerateTokenResponse{Token: token}, nil
}

func (h *PlatformHandler) RegenerateSecretKeyForAgent(ctx context.Context, req *agentplatformv1.RegenerateSecretKeyForAgentRequest) (*agentplatformv1.RegenerateSecretKeyForAgentResponse, error) {
	a, err := h.svc.requireAgentByUsername(ctx, req.ActingUserId, req.AgentUsername)
	if err != nil {
		return nil, err
	}
	secretKey, err := h.svc.RegenerateSecretKey(ctx, a.UserID)
	if err != nil {
		return nil, err
	}
	return &agentplatformv1.RegenerateSecretKeyForAgentResponse{SecretKey: secretKey}, nil
}

func (h *PlatformHandler) SetMiniAppForAgent(ctx context.Context, req *agentplatformv1.SetMiniAppForAgentRequest) (*agentplatformv1.SetMiniAppForAgentResponse, error) {
	a, err := h.svc.requireAgentByUsername(ctx, req.ActingUserId, req.AgentUsername)
	if err != nil {
		return nil, err
	}
	if err := h.svc.SetMiniApp(ctx, a.UserID, req.Enabled, req.Url, req.AllowedOrigins, int16(req.Permissions)); err != nil { //nolint:gosec
		return nil, err
	}
	return &agentplatformv1.SetMiniAppForAgentResponse{}, nil
}

func (h *PlatformHandler) InitAgentRoot(ctx context.Context, _ *agentplatformv1.InitAgentRootRequest) (*agentplatformv1.InitAgentRootResponse, error) {
	agentUserID, token, secretKey, created, err := h.svc.InitAgentRoot(ctx)
	if err != nil {
		return nil, err
	}
	return &agentplatformv1.InitAgentRootResponse{
		AgentUserId: agentUserID,
		Token:       token,
		Created:     created,
		SecretKey:   secretKey,
	}, nil
}
