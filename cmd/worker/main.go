package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"go.uber.org/zap"

	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-server/internal/domain/user"
	"github.com/kerynex/kerynex-server/internal/domain/worker"
	"github.com/kerynex/kerynex-server/internal/infra"
	"github.com/kerynex/kerynex-server/pkg/version"
	"github.com/kerynex/kerynex-x/kxconfig"
	"github.com/kerynex/kerynex-x/kxconfig/awssm"
	"github.com/kerynex/kerynex-x/kxlog"
	"github.com/spf13/cobra"
)

func main() {
	root := &cobra.Command{
		Use:          "worker",
		Short:        "Kerynex IM Worker — webhook delivery",
		SilenceUsage: true,
		RunE:         run,
	}
	awssm.RegisterFlags(root)

	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}

func run(cmd *cobra.Command, _ []string) error {
	kxlog.Info("worker starting", zap.String("version", version.GitVersion))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg := &config.WorkerConfig{}
	if err := kxconfig.LoadFromFlags(ctx, cmd, cfg, awssm.SourceFromFlags(cmd)); err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	d, err := setup(ctx, cfg)
	if err != nil {
		return err
	}
	defer d.Close()

	// Start webhook consumer.
	webhookConsumer := worker.NewWebhookConsumer(d.PG)
	if err := webhookConsumer.Start(d.JS); err != nil {
		return err
	}
	defer func() { _ = webhookConsumer.Stop() }()

	if cfg.FCM.Enabled {
		fcmSender, err := worker.NewFCMSender(ctx, cfg.FCM)
		if err != nil {
			return err
		}
		deviceRepo := user.NewPGDeviceRepo(d.PG)
		offlinePushConsumer := worker.NewOfflinePushConsumer(fcmSender, deviceRepo)
		if err := offlinePushConsumer.Start(d.JS); err != nil {
			return err
		}
		defer func() { _ = offlinePushConsumer.Stop() }()
		kxlog.Info("FCM offline push consumer started",
			zap.String("project_id", cfg.FCM.ProjectID),
		)
	} else {
		kxlog.Info("FCM offline push consumer disabled")
	}

	go worker.RunReminders(ctx, d.PG)
	healthSrv, _ := infra.StartHealthServer(cfg.Health)

	<-ctx.Done()
	kxlog.Info("worker shutting down")
	if healthSrv != nil {
		_ = healthSrv.Close()
	}
	return nil
}
