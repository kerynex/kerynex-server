package main

import (
	"context"
	"fmt"

	agentplatformv1 "github.com/kerynex/kerynex-server/pkg/proto/interservice/agent/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-x/kxconfig"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
)

// defaultSignature is the signature set on AgentRoot during self-registration.
const defaultSignature = "Your AI agent management assistant — create, configure, and manage agents with ease."

// PlatformClient wraps the AgentPlatformService gRPC client.
type PlatformClient struct {
	client agentplatformv1.AgentPlatformServiceClient
	conn   *grpc.ClientConn
}

func NewPlatformClient(addr string, tlsCfg kxconfig.TLSConfig) (*PlatformClient, error) {
	var creds grpc.DialOption
	if tlsCfg.Enabled() {
		tc, err := tlsCfg.ClientTLSConfig()
		if err != nil {
			return nil, fmt.Errorf("grpc client tls: %w", err)
		}
		creds = grpc.WithTransportCredentials(credentials.NewTLS(tc))
	} else {
		creds = grpc.WithTransportCredentials(insecure.NewCredentials())
	}
	conn, err := grpc.NewClient(addr, creds)
	if err != nil {
		return nil, fmt.Errorf("connect grpc %s: %w", addr, err)
	}
	return &PlatformClient{
		client: agentplatformv1.NewAgentPlatformServiceClient(conn),
		conn:   conn,
	}, nil
}

func (c *PlatformClient) Close() {
	_ = c.conn.Close()
}

func (c *PlatformClient) CreateAgent(ctx context.Context, actingUserID int32, username, name, signature string) (*agentplatformv1.CreateAgentResponse, error) {
	return c.client.CreateAgent(ctx, &agentplatformv1.CreateAgentRequest{
		ActingUserId: actingUserID,
		Username:     username,
		Name:         name,
		Signature:    signature,
	})
}

func (c *PlatformClient) ListMyAgents(ctx context.Context, actingUserID int32) ([]*sharedv1.AgentProfile, error) {
	resp, err := c.client.ListMyAgents(ctx, &agentplatformv1.ListMyAgentsRequest{
		ActingUserId: actingUserID,
	})
	if err != nil {
		return nil, err
	}
	return resp.Agents, nil
}

func (c *PlatformClient) GetAgent(ctx context.Context, actingUserID int32, agentUsername string) (*agentplatformv1.GetAgentForAgentResponse, error) {
	return c.client.GetAgentForAgent(ctx, &agentplatformv1.GetAgentForAgentRequest{
		ActingUserId:  actingUserID,
		AgentUsername: agentUsername,
	})
}

func (c *PlatformClient) DeleteAgent(ctx context.Context, actingUserID int32, agentUsername string) error {
	_, err := c.client.DeleteAgentForAgent(ctx, &agentplatformv1.DeleteAgentForAgentRequest{
		ActingUserId:  actingUserID,
		AgentUsername: agentUsername,
	})
	return err
}

func (c *PlatformClient) RegenerateToken(ctx context.Context, actingUserID int32, agentUsername string) (string, error) {
	resp, err := c.client.RegenerateToken(ctx, &agentplatformv1.RegenerateTokenRequest{
		ActingUserId:  actingUserID,
		AgentUsername: agentUsername,
	})
	if err != nil {
		return "", err
	}
	return resp.Token, nil
}

func (c *PlatformClient) RegenerateSecretKey(ctx context.Context, actingUserID int32, agentUsername string) (string, error) {
	resp, err := c.client.RegenerateSecretKeyForAgent(ctx, &agentplatformv1.RegenerateSecretKeyForAgentRequest{
		ActingUserId:  actingUserID,
		AgentUsername: agentUsername,
	})
	if err != nil {
		return "", err
	}
	return resp.SecretKey, nil
}

func (c *PlatformClient) SetDeliveryConfig(ctx context.Context, actingUserID int32, agentUsername string, deliveryMode sharedv1.AgentDeliveryMode, webhookURL string) error {
	req := &agentplatformv1.SetAgentConfigForAgentRequest{
		ActingUserId:  actingUserID,
		AgentUsername: agentUsername,
		DeliveryMode:  &deliveryMode,
	}
	if deliveryMode == sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBHOOK && webhookURL != "" {
		req.WebhookUrl = &webhookURL
	}
	_, err := c.client.SetAgentConfigForAgent(ctx, req)
	return err
}

func (c *PlatformClient) SetCommands(ctx context.Context, actingUserID int32, agentUsername string, commands []*sharedv1.AgentCommandInfo) error {
	_, err := c.client.SetAgentConfigForAgent(ctx, &agentplatformv1.SetAgentConfigForAgentRequest{
		ActingUserId:  actingUserID,
		AgentUsername: agentUsername,
		Commands:      &sharedv1.AgentCommandList{Items: commands},
	})
	return err
}

func (c *PlatformClient) SetMiniApp(ctx context.Context, actingUserID int32, agentUsername string, enabled bool, url string, allowedOrigins []string, permissions int32) error {
	_, err := c.client.SetMiniAppForAgent(ctx, &agentplatformv1.SetMiniAppForAgentRequest{
		ActingUserId:   actingUserID,
		AgentUsername:  agentUsername,
		Enabled:        enabled,
		Url:            url,
		AllowedOrigins: allowedOrigins,
		Permissions:    permissions,
	})
	return err
}

func (c *PlatformClient) SetVisibility(ctx context.Context, actingUserID int32, agentUsername string, visibility sharedv1.AgentVisibility) error {
	_, err := c.client.SetAgentConfigForAgent(ctx, &agentplatformv1.SetAgentConfigForAgentRequest{
		ActingUserId:  actingUserID,
		AgentUsername: agentUsername,
		Visibility:    &visibility,
	})
	return err
}

// AddCommand adds a single command to an agent's existing command list.
func (c *PlatformClient) AddCommand(ctx context.Context, actingUserID int32, agentUsername, cmdName, description string) error {
	resp, err := c.GetAgent(ctx, actingUserID, agentUsername)
	if err != nil {
		return err
	}
	existing := resp.GetProfile().GetCommands()

	// Remove existing command with same name, then append the new one.
	updated := make([]*sharedv1.AgentCommandInfo, 0, len(existing)+1)
	for _, cmd := range existing {
		if cmd.GetCommand() != cmdName {
			updated = append(updated, cmd)
		}
	}
	updated = append(updated, &sharedv1.AgentCommandInfo{Command: cmdName, Description: description})

	return c.SetCommands(ctx, actingUserID, agentUsername, updated)
}

// RemoveCommand removes a single command from an agent's command list.
func (c *PlatformClient) RemoveCommand(ctx context.Context, actingUserID int32, agentUsername, cmdName string) error {
	resp, err := c.GetAgent(ctx, actingUserID, agentUsername)
	if err != nil {
		return err
	}
	existing := resp.GetProfile().GetCommands()

	var updated []*sharedv1.AgentCommandInfo
	for _, cmd := range existing {
		if cmd.GetCommand() != cmdName {
			updated = append(updated, cmd)
		}
	}

	if len(updated) == len(existing) {
		return fmt.Errorf("command /%s not found", cmdName)
	}
	return c.SetCommands(ctx, actingUserID, agentUsername, updated)
}

// SelfRegister updates AgentRoot's own commands, delivery mode, and signature
// via platform RPCs. This is called on startup to ensure the state stays in
// sync with the binary.
func (c *PlatformClient) SelfRegister(ctx context.Context, actingUserID int32, commands []*sharedv1.AgentCommandInfo) error {
	// Update commands and delivery mode.
	cfgReq := &agentplatformv1.SetAgentConfigForAgentRequest{
		ActingUserId:  actingUserID,
		AgentUsername: "agentroot",
		Commands:      &sharedv1.AgentCommandList{Items: commands},
		DeliveryMode:  new(sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBSOCKET),
	}
	if _, err := c.client.SetAgentConfigForAgent(ctx, cfgReq); err != nil {
		return err
	}

	// Update signature.
	sig := defaultSignature
	_, err := c.client.UpdateProfileForAgent(ctx, &agentplatformv1.UpdateProfileForAgentRequest{
		ActingUserId:  actingUserID,
		AgentUsername: "agentroot",
		Signature:     &sig,
	})
	return err
}
