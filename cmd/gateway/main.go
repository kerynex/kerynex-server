package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/kerynex/kerynex-server/internal/session"
	"github.com/kerynex/kerynex-x/kxlog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go.uber.org/zap"

	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-server/internal/domain/agent"
	"github.com/kerynex/kerynex-server/internal/domain/gateway"
	"github.com/kerynex/kerynex-server/internal/infra"
	"github.com/kerynex/kerynex-server/internal/middleware"
	"github.com/kerynex/kerynex-server/pkg/version"
	"github.com/kerynex/kerynex-x/kxconfig"
	"github.com/kerynex/kerynex-x/kxconfig/awssm"
	"github.com/spf13/cobra"
)

const shutdownTimeout = 10 * time.Second

const readHeaderTimeout = 5 * time.Second

func main() {
	root := &cobra.Command{
		Use:          "gateway",
		Short:        "Kerynex IM Gateway — WebSocket long connections",
		SilenceUsage: true,
		RunE:         run,
	}
	awssm.RegisterFlags(root)

	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}

func run(cmd *cobra.Command, _ []string) error {
	kxlog.Info("gateway starting", zap.String("version", version.GitVersion))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg := &config.GatewayConfig{}
	if err := kxconfig.LoadFromFlags(ctx, cmd, cfg, awssm.SourceFromFlags(cmd)); err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	d, err := setup(ctx, cfg)
	if err != nil {
		return err
	}
	defer d.Close()

	pub := infra.NewPublisher(d.JS)
	sessionLookup := session.Store{Redis: d.Redis, DB: d.DB}
	agentRepo := agent.NewPGRepo(d.DB)
	agentTokenLookup := gateway.NewRedisWithDBFallbackLookup(d.Redis, agentRepo)
	wsHandler := gateway.NewHandler(d.Redis, d.JS, pub, sessionLookup, agentTokenLookup, cfg.CORS.AllowedOrigins)
	wsHandler.Grants = d.DB

	addr := fmt.Sprintf("%s:%d", cfg.Listen.Host, cfg.Listen.Port)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.Handle("/ws", wsHandler)

	handler := middleware.NewCORSMiddleware(cfg.CORS, mux)

	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
	}

	errCh := make(chan error, 1)
	go func() {
		kxlog.Info("gateway listening", zap.String("addr", addr))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		kxlog.Info("gateway shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		return err
	}
}
