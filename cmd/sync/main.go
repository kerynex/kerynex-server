package main

import (
	"context"
	"fmt"
	"github.com/kerynex/kerynex-x/kxlog"
	"os"
	"os/signal"
	"syscall"

	"go.uber.org/zap"

	"github.com/kerynex/kerynex-server/internal/config"
	domainsync "github.com/kerynex/kerynex-server/internal/domain/sync"
	"github.com/kerynex/kerynex-server/internal/infra"
	"github.com/kerynex/kerynex-server/internal/storage"
	"github.com/kerynex/kerynex-server/pkg/version"
	"github.com/kerynex/kerynex-x/kxconfig"
	"github.com/kerynex/kerynex-x/kxconfig/awssm"
	"github.com/spf13/cobra"
)

func main() {
	root := &cobra.Command{
		Use:          "sync",
		Short:        "Kerynex IM Sync — message persistence and push routing",
		SilenceUsage: true,
		RunE:         run,
	}
	root.Flags().Bool("backfill-threads", false, "Index existing ScyllaDB replies offline and exit")
	awssm.RegisterFlags(root)

	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}

func run(cmd *cobra.Command, _ []string) error {
	kxlog.Info("sync starting", zap.String("version", version.GitVersion))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg := &config.SyncConfig{}
	if err := kxconfig.LoadFromFlags(ctx, cmd, cfg, awssm.SourceFromFlags(cmd)); err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	if backfill, _ := cmd.Flags().GetBool("backfill-threads"); backfill {
		if cfg.Storage.Message != config.Scylla {
			return fmt.Errorf("thread backfill requires ScyllaDB message storage")
		}
		session, err := infra.NewScylla(cfg.Scylla)
		if err != nil {
			return err
		}
		defer session.Close()
		n, err := storage.BackfillThreadRoots(ctx, session)
		if err != nil {
			return fmt.Errorf("backfill stopped after %d replies: %w", n, err)
		}
		kxlog.Info("thread backfill complete", zap.Int64("replies", n))
		return nil
	}

	d, err := setup(ctx, cfg)
	if err != nil {
		return err
	}
	defer d.Close()
	msgRepo := d.Stores.Messages
	convRepo := domainsync.NewConversationRepo(d.PG)
	updateRepo := domainsync.NewUpdateRepo(d.Stores.Updates)
	deviceRepo := domainsync.NewDeviceRepo(d.PG, d.Redis)
	agentRepo := domainsync.NewAgentRepo(d.PG, d.Redis)

	// Start MESSAGES consumer.
	msgConsumer := domainsync.NewMessageConsumer(msgRepo, convRepo, d.Pub)
	if err := msgConsumer.Start(d.JS); err != nil {
		return err
	}
	defer func() { _ = msgConsumer.Stop() }()

	// Start UPDATES consumer.
	entityRepo := domainsync.NewEntityRepo(d.PG)
	updateConsumer := domainsync.NewUpdateConsumer(updateRepo, deviceRepo, agentRepo, entityRepo, entityRepo, d.Pub)
	if err := updateConsumer.Start(d.JS); err != nil {
		return err
	}
	defer func() { _ = updateConsumer.Stop() }()

	kxlog.Info("sync started",
		zap.String("consumers", "sync-messages, sync-updates"),
	)

	healthSrv, _ := infra.StartHealthServer(cfg.Health)

	<-ctx.Done()
	kxlog.Info("sync shutting down")
	if healthSrv != nil {
		_ = healthSrv.Close()
	}
	return nil
}
