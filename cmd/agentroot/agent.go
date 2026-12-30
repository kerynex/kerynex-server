package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"time"

	"charm.land/fantasy"
	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-x/agentic"
	"github.com/kerynex/kerynex-x/agentic/llmconfig"
	"github.com/kerynex/kerynex-x/agentic/tools"
	"github.com/kerynex/kerynex-x/client"
	"github.com/kerynex/kerynex-x/kxlog"
	"github.com/kerynex/kerynex-x/kxutil"
	"go.uber.org/zap"
)

const shutdownTimeout = 10 * time.Second

// App holds the fully wired application components.
type App struct {
	engine   *agentic.Engine
	client   *client.Client
	platform *PlatformClient
	cfg      *config.AgentRootConfig
}

// NewApp wires all components and returns an App.
func NewApp(cfg *config.AgentRootConfig) (*App, error) {
	ctx := context.Background()

	// 1. PlatformClient (kerynex-server interservice gRPC).
	platform, err := NewPlatformClient(cfg.Platform.Addr, cfg.Platform.TLS)
	if err != nil {
		return nil, fmt.Errorf("connect platform grpc: %w", err)
	}

	// 2. Kerynex IM client.
	kerynexClient := client.New(cfg.Token, cfg.API.Addr,
		client.WithSecretKey(cfg.SecretKey),
	)

	// 3. Slash commands and LLM tools.
	cmds := newCommands(platform)
	agentTools := newAgentTools(platform)
	// Use individual basic tools, excluding the generic send_card which
	// conflicts with agentroot's custom send_card (different schema).
	imTools := []fantasy.AgentTool{
		tools.SendText(kerynexClient),
		tools.EditMessage(kerynexClient),
		tools.ReplyMessage(kerynexClient),
		tools.ClearContext(),
	}

	// 4. Build Fantasy agent via llmconfig registry.
	registry, err := llmconfig.NewRegistry(cfg.LLM)
	if err != nil {
		return nil, fmt.Errorf("build LLM registry: %w", err)
	}
	model, err := registry.Model(ctx, cfg.LLMModel)
	if err != nil {
		return nil, fmt.Errorf("create language model %q: %w", cfg.LLMModel, err)
	}
	agent := fantasy.NewAgent(model,
		fantasy.WithTools(append(agentTools, imTools...)...),
		fantasy.WithStopConditions(fantasy.StepCountIs(cfg.LLMMaxSteps)),
	)

	// 5. Router (slash commands + card actions → LLM fallback).
	router := agentic.NewRouter(
		agentic.WithCommands(cmds...),
		agentic.WithCardAction("create_agent", cardActionCreateAgent(platform)),
		agentic.WithCardAction("set_webhook", cardActionSetWebhook(platform)),
	)

	// 6. Resolve selfID for AgentFilterMiddleware.
	selfID, _ := kerynexClient.SelfUserID(ctx)
	dedup := agentic.NewInMemoryDedup(5 * time.Minute)

	// 7. Engine with middleware chain.
	engineOpts := []agentic.EngineOption{
		agentic.WithAgent(agent),
		agentic.WithRouter(router),
		agentic.WithMemory(agentic.NewInMemoryMemory()),
		agentic.WithStreamMode(),
		agentic.WithSystemPrompt(systemPrompt),
		agentic.WithEventHandler(agentic.LoggingEventHandler{}),
		agentic.WithMaxTokens(int64(cfg.LLMMaxOutputTokens)),
		agentic.WithErrorHandler(func(ctx context.Context, update *agentic.IncomingUpdate, err error) error {
			kxlog.Error("LLM error", zap.Int32("user_id", update.UserID), zap.String("error_type", fmt.Sprintf("%T", err)))
			return agentic.SendText(ctx, update.Channel, update.ConversationID,
				"Sorry, I encountered an error. Please try again.")
		}),
		agentic.WithMiddleware(
			agentic.RecoveryMiddleware(),
			agentic.AgentFilterMiddleware(selfID),
			agentic.DedupMiddleware(dedup),
		),
	}
	if cfg.LLMTemperature != nil {
		engineOpts = append(engineOpts, agentic.WithTemperature(*cfg.LLMTemperature))
	}
	engine, err := agentic.NewEngine(engineOpts...)
	if err != nil {
		return nil, err
	}

	return &App{
		engine:   engine,
		client:   kerynexClient,
		platform: platform,
		cfg:      cfg,
	}, nil
}

// Run starts the healthz server first, then registers commands with the
// platform via WebSocket delivery mode and connects the WebSocket.
// Blocks until ctx is cancelled.
func (a *App) Run(ctx context.Context) error {
	defer a.Shutdown()

	// Start minimal HTTP server for healthz before any dependency checks,
	// so the container is marked healthy regardless of server availability.
	addr := fmt.Sprintf("%s:%d", a.cfg.Listen.Host, a.cfg.Listen.Port)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			kxlog.Error("healthz server error", zap.Error(err))
		}
	}()

	kxlog.Info("agentroot healthz ready", zap.String("healthz", addr))

	// Wait for server to become available, resolve self ID, then register.
	selfID, err := a.resolveSelfIDWithBackoff(ctx)
	if err != nil {
		return fmt.Errorf("resolve self user id: %w", err)
	}
	if err := a.registerWithBackoff(ctx, selfID); err != nil {
		return fmt.Errorf("register with platform: %w", err)
	}

	kxlog.Info("agentroot connecting via websocket",
		zap.String("server", a.cfg.API.Addr),
	)

	// Connect WebSocket — blocks until ctx is cancelled or fatal error.
	var wsOpts []client.WSOption
	if a.cfg.GatewayWSURL != "" {
		wsOpts = append(wsOpts, client.WithGatewayURL(a.cfg.GatewayWSURL))
	}
	wsErr := a.client.ConnectWebSocket(ctx, privateManagement(selfID, a.engine.Handle), wsOpts...)

	// Shutdown healthz server.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)

	return wsErr
}

// resolveSelfIDWithBackoff retries SelfUserID with exponential backoff,
// waiting for the server to become available.
func (a *App) resolveSelfIDWithBackoff(ctx context.Context) (int32, error) {
	const (
		baseDelay = 2 * time.Second
		maxDelay  = 30 * time.Second
	)

	attempt := 0
	for {
		attempt++
		selfID, err := a.client.SelfUserID(ctx)
		if err == nil {
			return selfID, nil
		}

		if ctx.Err() != nil {
			return 0, ctx.Err()
		}

		delay := time.Duration(math.Min(float64(baseDelay)*math.Pow(2, float64(attempt-1)), float64(maxDelay)))
		kxlog.Warn("resolve self user id failed, retrying",
			zap.Error(err),
			zap.Int("attempt", attempt),
			zap.Duration("delay", delay),
		)

		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(delay):
		}
	}
}

// registerWithBackoff retries SelfRegister with exponential backoff.
// Blocks until successful or ctx is cancelled.
func (a *App) registerWithBackoff(ctx context.Context, selfID int32) error {
	commands := AgentRootCommands()
	const (
		baseDelay = 2 * time.Second
		maxDelay  = 30 * time.Second
	)

	attempt := 0
	for {
		attempt++
		kxlog.Info("registering commands with platform",
			zap.Int("attempt", attempt),
			zap.Int("commands", len(commands)),
		)

		err := a.platform.SelfRegister(ctx, selfID, commands)
		if err == nil {
			kxlog.Info("platform registration successful")
			return nil
		}

		if ctx.Err() != nil {
			return ctx.Err()
		}

		delay := time.Duration(math.Min(float64(baseDelay)*math.Pow(2, float64(attempt-1)), float64(maxDelay)))
		kxlog.Warn("platform registration failed, retrying",
			zap.Error(err),
			zap.Duration("delay", delay),
		)

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

// Shutdown performs graceful shutdown.
func (a *App) Shutdown() {
	a.platform.Close()
	kxlog.Info("shutdown complete")
}

// Block recognizable credentials before the router, memory and model see them.
var credentialText = regexp.MustCompile(`kx[ars]_[A-Za-z0-9_-]{16,}|(?i:secret[ _-]?key)[^a-zA-Z0-9_-]*[a-zA-Z0-9_-]{43}`)

// All management replies, including card submissions, belong to the sender's
// direct conversation with this account. A group mention is never sufficient.
func privateManagement(selfID int32, next agentic.Handler) agentic.Handler {
	return func(ctx context.Context, update *agentic.IncomingUpdate) error {
		if selfID <= 0 || update == nil || update.UserID <= 0 || update.UserID == selfID ||
			update.ConversationID != kxutil.PrivateConversationID(selfID, update.UserID) {
			return nil
		}
		if credentialText.MatchString(update.Text) {
			return agentic.SendText(ctx, update.Channel, update.ConversationID,
				"This message appears to contain credentials. Revoke any exposed credentials and try again without them.")
		}
		return next(ctx, update)
	}
}
