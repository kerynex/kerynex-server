//go:build e2e

package e2etest

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	"github.com/kerynex/kerynex-proto/gen/go/api/v1/apiv1connect"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
)

var testVerifyCode string

func TestMain(m *testing.M) {
	testVerifyCode = os.Getenv("KERYNEX_E2E_VERIFY_CODE")
	if len(testVerifyCode) != 6 || strings.Trim(testVerifyCode, "0123456789") != "" {
		log.Fatal("KERYNEX_E2E_VERIFY_CODE must contain six digits for the isolated test server")
	}
	addr := os.Getenv("KERYNEX_SERVER")
	if addr == "" {
		addr = "http://localhost:8080"
	}
	wsAddr := os.Getenv("KERYNEX_GATEWAY")
	if wsAddr == "" {
		wsAddr = "ws://localhost:8444"
	}
	c := http.DefaultClient
	var options []connect.ClientOption
	var coverage *rpcCoverage
	if codec := os.Getenv("KERYNEX_E2E_CODEC"); codec != "" {
		switch codec {
		case "json":
			options = append(options, connect.WithProtoJSON())
		case "proto":
			// Protobuf is the Connect default.
		default:
			log.Fatal("unknown integration codec")
		}
		coverage = &rpcCoverage{calls: make(map[string]int), contentType: "application/" + codec}
		options = append(options, connect.WithInterceptors(connect.UnaryInterceptorFunc(coverage.observe)))
	}
	env = &Env{
		Help:         apiv1connect.NewHelpServiceClient(c, addr, options...),
		Tasks:        apiv1connect.NewTaskServiceClient(c, addr, options...),
		Activity:     apiv1connect.NewActivityServiceClient(c, addr, options...),
		Workspace:    apiv1connect.NewWorkspaceServiceClient(c, addr, options...),
		Safety:       apiv1connect.NewSafetyServiceClient(c, addr, options...),
		Auth:         apiv1connect.NewAuthServiceClient(c, addr, options...),
		User:         apiv1connect.NewUserServiceClient(c, addr, options...),
		Contact:      apiv1connect.NewContactServiceClient(c, addr, options...),
		Conversation: apiv1connect.NewConversationServiceClient(c, addr, options...),
		Message:      apiv1connect.NewMessageServiceClient(c, addr, options...),
		Group:        apiv1connect.NewGroupServiceClient(c, addr, options...),
		Agent:        apiv1connect.NewAgentServiceClient(c, addr, options...),
		Sync:         apiv1connect.NewSyncServiceClient(c, addr, options...),
		Push:         apiv1connect.NewPushServiceClient(c, addr, options...),
		Media:        apiv1connect.NewMediaServiceClient(c, addr, options...),
		GatewayWSURL: wsAddr,
		ServerAddr:   addr,
	}

	// Wait for services to be ready before running tests.
	waitForReady(addr, wsAddr)

	// Resolve AgentRoot user ID by registering a temp user and looking up the username.
	resolveAgentRoot()

	status := m.Run()
	if coverage != nil && !coverage.report() {
		status = 1
	}
	os.Exit(status)
}

// waitForReady polls the Server health endpoint and Gateway health
// endpoint until both respond, or exits after 60 seconds.
func waitForReady(serverAddr, wsAddr string) {
	// Server: GET /healthz
	serverHealth := serverAddr + "/healthz"
	// Gateway: derive HTTP health URL from WS URL (ws://host:port → http://host:port/healthz)
	gatewayHealth := strings.Replace(strings.Replace(wsAddr, "ws://", "http://", 1), "wss://", "https://", 1) + "/healthz"

	deadline := time.Now().Add(60 * time.Second)
	for _, endpoint := range []string{serverHealth, gatewayHealth} {
		for time.Now().Before(deadline) {
			ctx, cancel := context.WithDeadline(context.Background(), deadline)
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil) //nolint:gosec // The test operator selects the isolated server.
			if err != nil {
				cancel()
				log.Fatal("invalid health endpoint")
			}
			resp, err := http.DefaultClient.Do(req) //nolint:gosec // Health check targets the configured test server.
			cancel()
			if err == nil {
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					log.Print("health check passed")
					break
				}
			}
			time.Sleep(500 * time.Millisecond)
		}
		if time.Now().After(deadline) {
			fmt.Fprintln(os.Stderr, "health check timed out")
			os.Exit(1)
		}
	}
}

// resolveAgentRoot registers a temporary user and discovers AgentRoot
// via the featured agents list — the same way a real user would find it.
func resolveAgentRoot() {
	ctx := context.Background()
	phone := RandomPhone()

	reqResp, err := env.Auth.RequestVerifyCode(ctx, connect.NewRequest(&apiv1.RequestVerifyCodeRequest{
		IdentityType:  apiv1.IdentityType_IDENTITY_TYPE_PHONE,
		IdentityValue: phone,
	}))
	if err != nil {
		log.Fatalf("resolve agentroot: request code: %v", err)
	}
	verifyResp, err := env.Auth.VerifyCode(ctx, connect.NewRequest(&apiv1.VerifyCodeRequest{
		VerifyToken: reqResp.Msg.VerifyToken,
		Code:        testVerifyCode,
		DeviceInfo: &apiv1.DeviceInput{
			DeviceId:   "e2e-init",
			DeviceType: sharedv1.DeviceType_DEVICE_TYPE_CLI,
			DeviceName: "E2E-Init",
			AppVersion: "0.0.1",
		},
	}))
	if err != nil {
		log.Fatalf("resolve agentroot: verify: %v", err)
	}
	token := verifyResp.Msg.AccessToken

	resp, err := env.Agent.ListFeaturedAgents(ctx, WithAuth(token, &apiv1.ListFeaturedAgentsRequest{Limit: 50}))
	if err != nil {
		log.Fatalf("resolve agentroot: list featured: %v", err)
	}
	for _, agent := range resp.Msg.Agents {
		if agent.User.Username == "agentroot" {
			agentRootUserID = agent.User.UserId
			log.Printf("agentroot discovered via featured list: user_id=%d", agentRootUserID)
			return
		}
	}
	log.Fatalf("agentroot not found in featured agents list")
}
