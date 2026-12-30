//go:build e2e

package e2etest

import (
	"context"
	"testing"

	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAgent_ListFeatured(t *testing.T) {
	ctx := context.Background()
	_, token := env.RegisterUser(t)

	resp, err := env.Agent.ListFeaturedAgents(ctx, WithAuth(token, &apiv1.ListFeaturedAgentsRequest{Limit: 10}))
	require.NoError(t, err)
	assert.NotEmpty(t, resp.Msg.Agents, "AgentRoot should appear in featured list")
}

func TestAgent_GetInfo(t *testing.T) {
	ctx := context.Background()
	_, token := env.RegisterUser(t)

	// AgentRoot user_id resolved at startup.
	resp, err := env.Agent.GetAgentInfo(ctx, WithAuth(token, &apiv1.GetAgentInfoRequest{AgentUserId: agentRootUserID}))
	require.NoError(t, err)
	assert.Equal(t, agentRootUserID, resp.Msg.Agent.User.UserId)
	assert.Equal(t, sharedv1.AgentStatus_AGENT_STATUS_ACTIVE, resp.Msg.Agent.Status)
}
