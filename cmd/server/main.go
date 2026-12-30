package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/kerynex/kerynex-x/kxlog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go.uber.org/zap"

	postgresmigrations "github.com/kerynex/kerynex-server/db/postgres"
	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-server/internal/infra"
	"github.com/kerynex/kerynex-server/pkg/version"
	"github.com/kerynex/kerynex-x/kxconfig"
	"github.com/kerynex/kerynex-x/kxconfig/awssm"
	"github.com/spf13/cobra"
)

// shutdownTimeout is the maximum duration to wait for in-flight
// requests to complete during graceful shutdown.
const shutdownTimeout = 10 * time.Second

// readHeaderTimeout limits how long the server waits for a client to
// send request headers. Prevents slowloris-style attacks.
const readHeaderTimeout = 5 * time.Second

func main() {
	root := &cobra.Command{
		Use:          "server",
		Short:        "Kerynex IM Server — all business logic",
		SilenceUsage: true,
		RunE:         run,
	}
	awssm.RegisterFlags(root)
	root.Flags().Bool("migrate-postgres", false, "Apply PostgreSQL migrations and exit without starting services")

	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}

func run(cmd *cobra.Command, _ []string) error {
	kxlog.Info("server starting", zap.String("version", version.GitVersion))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg := &config.ServerConfig{}
	if err := kxconfig.LoadFromFlags(ctx, cmd, cfg, awssm.SourceFromFlags(cmd)); err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	migrate, _ := cmd.Flags().GetBool("migrate-postgres")
	if migrate {
		migrationCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		pool, err := infra.NewPostgres(migrationCtx, cfg.Postgres)
		if err != nil {
			return err
		}
		defer pool.Close()
		version, err := postgresmigrations.Migrate(migrationCtx, pool)
		if err != nil {
			return fmt.Errorf("migrate postgres: %w", err)
		}
		kxlog.Info("postgres migration complete", zap.Int64("schema_version", version))
		return nil
	}

	d, err := setup(ctx, cfg)
	if err != nil {
		return err
	}
	defer d.Close()

	mux, grpcSrv, err := routes(ctx, d, cfg)
	if err != nil {
		return err
	}

	addr := fmt.Sprintf("%s:%d", cfg.Listen.Host, cfg.Listen.Port)
	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: readHeaderTimeout,
		BaseContext: func(_ net.Listener) context.Context {
			return ctx
		},
	}

	errCh := make(chan error, 2)
	go func() {
		kxlog.Info("server listening", zap.String("addr", addr))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	// Start gRPC server for interservice communication.
	grpcAddr := fmt.Sprintf("%s:%d", cfg.GRPC.Listen.Host, cfg.GRPC.Listen.Port)
	grpcLis, err := new(net.ListenConfig).Listen(ctx, "tcp", grpcAddr)
	if err != nil {
		return fmt.Errorf("grpc listen: %w", err)
	}
	go func() {
		kxlog.Info("grpc server listening", zap.String("addr", grpcAddr))
		if err := grpcSrv.Serve(grpcLis); err != nil {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		kxlog.Info("server shutting down")
		grpcSrv.GracefulStop()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err = <-errCh:
		return err
	}
}
