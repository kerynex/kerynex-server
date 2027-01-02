package main

import (
	"context"
	"fmt"
	"net/http"

	"connectrpc.com/connect"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/kerynex/kerynex-proto/gen/go/api/v1/apiv1connect"
	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-server/internal/domain/agent"
	"github.com/kerynex/kerynex-server/internal/domain/auth"
	"github.com/kerynex/kerynex-server/internal/domain/contact"
	"github.com/kerynex/kerynex-server/internal/domain/conversation"
	"github.com/kerynex/kerynex-server/internal/domain/group"
	"github.com/kerynex/kerynex-server/internal/domain/media"
	"github.com/kerynex/kerynex-server/internal/domain/message"
	"github.com/kerynex/kerynex-server/internal/domain/push"
	"github.com/kerynex/kerynex-server/internal/domain/sync"
	"github.com/kerynex/kerynex-server/internal/domain/user"
	"github.com/kerynex/kerynex-server/internal/middleware"
	agentplatformv1 "github.com/kerynex/kerynex-server/pkg/proto/interservice/agent/v1"
)

func routes(ctx context.Context, d *deps, cfg *config.ServerConfig) (http.Handler, *grpc.Server, error) {
	svc, err := initServices(ctx, d, cfg)
	if err != nil {
		return nil, nil, fmt.Errorf("init services: %w", err)
	}

	// Interceptors.
	recoverInterceptor := middleware.NewRecoverInterceptor()
	loggingInterceptor := middleware.NewLoggingInterceptor()
	validateInterceptor, err := middleware.NewValidateInterceptor()
	if err != nil {
		return nil, nil, err
	}

	baseInterceptors := []connect.Interceptor{recoverInterceptor, loggingInterceptor, validateInterceptor}
	if !cfg.RateLimit.Disabled {
		rl := middleware.NewRateLimitInterceptor(d.Redis, middleware.RateLimitConfig{
			MaxRequests: cfg.RateLimit.MaxRequests,
			Window:      cfg.RateLimit.Window,
		})
		baseInterceptors = []connect.Interceptor{recoverInterceptor, rl, loggingInterceptor, validateInterceptor}
	}

	unifiedAuth := middleware.NewUnifiedAuthInterceptor(svc.APIValidator, svc.AgentValidator)
	opts := connect.WithInterceptors(append(baseInterceptors, unifiedAuth)...)

	// Routes.
	mux := http.NewServeMux()

	// Health check.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	// api/v1
	mux.Handle(apiv1connect.NewHelpServiceHandler(message.Safety{Auth: svc.Auth, Messages: svc.Message}, opts))
	mux.Handle(apiv1connect.NewActivityServiceHandler(message.Activity{Messages: svc.Message}, opts))
	mux.Handle(apiv1connect.NewWorkspaceServiceHandler(message.Workspace{Messages: svc.Message}, opts))
	mux.Handle(apiv1connect.NewTaskServiceHandler(message.Tasks{Messages: svc.Message}, opts))
	mux.Handle(apiv1connect.NewSafetyServiceHandler(message.Safety{Auth: svc.Auth, Messages: svc.Message}, opts))
	mux.Handle(apiv1connect.NewAuthServiceHandler(auth.NewHandler(svc.Auth, cfg.Client), opts))
	mux.Handle(apiv1connect.NewUserServiceHandler(user.NewHandler(svc.User, svc.Contact), opts))
	mux.Handle(apiv1connect.NewContactServiceHandler(contact.NewHandler(svc.Contact, svc.UserRepo), opts))
	mux.Handle(apiv1connect.NewGroupServiceHandler(group.NewHandler(svc.Group, svc.UserRepo), opts))
	mux.Handle(apiv1connect.NewPushServiceHandler(push.NewHandler(svc.Push), opts))
	mux.Handle(apiv1connect.NewAgentServiceHandler(agent.NewHandler(svc.Agent, svc.UserRepo), opts))
	mux.Handle(apiv1connect.NewConversationServiceHandler(conversation.NewHandler(svc.Conversation, svc.User, svc.Group, svc.MessageRepo), opts))
	mux.Handle(apiv1connect.NewMessageServiceHandler(message.NewHandler(svc.Message, svc.Stream, svc.User), opts))
	if svc.Media != nil {
		mux.Handle(apiv1connect.NewMediaServiceHandler(media.NewHandler(svc.Media), opts))
	}
	mux.Handle(apiv1connect.NewSyncServiceHandler(sync.NewHandler(svc.Sync), opts))

	// interservice gRPC
	grpcValidate, err := middleware.NewGRPCValidateInterceptor()
	if err != nil {
		return nil, nil, err
	}
	var grpcOpts []grpc.ServerOption
	if cfg.GRPC.TLS.Enabled() {
		tc, tlsErr := cfg.GRPC.TLS.ServerTLSConfig()
		if tlsErr != nil {
			return nil, nil, fmt.Errorf("grpc tls: %w", tlsErr)
		}
		grpcOpts = append(grpcOpts, grpc.Creds(credentials.NewTLS(tc)))
	}
	grpcOpts = append(grpcOpts, grpc.ChainUnaryInterceptor(
		middleware.NewGRPCRecoverInterceptor(),
		middleware.NewGRPCErrorInterceptor(),
		middleware.NewGRPCLoggingInterceptor(),
		grpcValidate,
	))
	grpcSrv := grpc.NewServer(grpcOpts...)
	agentplatformv1.RegisterAgentPlatformServiceServer(grpcSrv, agent.NewPlatformHandler(svc.Agent, svc.UserRepo))

	return middleware.NewCORSMiddleware(cfg.CORS, mux), grpcSrv, nil
}
