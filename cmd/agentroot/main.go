package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-server/pkg/version"
	"github.com/kerynex/kerynex-x/kxconfig"
	"github.com/kerynex/kerynex-x/kxconfig/awssm"
	"github.com/kerynex/kerynex-x/kxlog"
	"github.com/spf13/cobra"
	"go.uber.org/zap"
)

func main() {
	root := &cobra.Command{
		Use:          "agentroot",
		Short:        "Kerynex AgentRoot — agent management via natural language",
		SilenceUsage: true,
		RunE:         run,
	}
	awssm.RegisterFlags(root)

	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}

func run(cmd *cobra.Command, _ []string) error {
	kxlog.Info("agentroot starting", zap.String("version", version.GitVersion))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg := &config.AgentRootConfig{}
	if err := kxconfig.LoadFromFlags(ctx, cmd, cfg, awssm.SourceFromFlags(cmd)); err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	kxlog.Setup(cfg.Log.Level)
	defer kxlog.Sync()

	app, err := NewApp(cfg)
	if err != nil {
		return fmt.Errorf("build agent: %w", err)
	}

	return app.Run(ctx)
}
