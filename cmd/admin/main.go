// Package main implements the admin CLI for one-off operations.
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	agentplatformv1 "github.com/kerynex/kerynex-server/pkg/proto/interservice/agent/v1"
	"github.com/kerynex/kerynex-server/pkg/version"
	"github.com/spf13/cobra"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

func main() {
	root := &cobra.Command{
		Use:          "admin",
		Short:        "Kerynex IM admin CLI",
		SilenceUsage: true,
		Version:      version.GitVersion,
	}

	root.AddCommand(erasuresCmd(), safetyCmd(), initAgentRootCmd(), demoUserCmd())

	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}

func initAgentRootCmd() *cobra.Command {
	var grpcAddr string

	cmd := &cobra.Command{
		Use:   "init-agentroot",
		Short: "Initialize the AgentRoot system agent and register its commands",
		RunE: func(_ *cobra.Command, _ []string) error {
			return runInitAgentRoot(grpcAddr)
		},
	}

	cmd.Flags().StringVar(&grpcAddr, "grpc-addr", "localhost:9090", "Server gRPC address")

	return cmd
}

func runInitAgentRoot(grpcAddr string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	conn, err := grpc.NewClient(grpcAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return fmt.Errorf("connect grpc: %w", err)
	}
	defer func() { _ = conn.Close() }()

	client := agentplatformv1.NewAgentPlatformServiceClient(conn)

	resp, err := client.InitAgentRoot(ctx, &agentplatformv1.InitAgentRootRequest{})
	if err != nil {
		return fmt.Errorf("init agentroot: %w", err)
	}

	if resp.Created {
		fmt.Println("AgentRoot created (new account)")
	} else {
		fmt.Println("AgentRoot already exists (token regenerated)")
	}
	fmt.Printf("Agent User ID: %d\n", resp.AgentUserId)
	fmt.Printf("Token: %s\n", resp.Token)
	fmt.Printf("Secret Key: %s\n", resp.SecretKey)

	return nil
}
