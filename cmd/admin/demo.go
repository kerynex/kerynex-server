package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-server/internal/domain/auth"
	"github.com/kerynex/kerynex-server/internal/domain/user"
	"github.com/kerynex/kerynex-server/internal/infra"
	"github.com/kerynex/kerynex-server/internal/model"
	"github.com/kerynex/kerynex-x/kxconfig"
	"github.com/spf13/cobra"
)

// Only synthetic identities are accepted. Passwords never appear in arguments.
func demoUserCmd() *cobra.Command {
	var file string
	cmd := &cobra.Command{
		Use: "create-demo-user NAME", Short: "Create a synthetic email account with a password from standard input",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if !regexp.MustCompile("^[a-z][a-z0-9]{3,19}$").MatchString(name) {
				return errors.New("expected 4-20 lowercase letters or digits starting with a letter")
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
			defer cancel()
			var cfg config.ServerConfig
			if err := kxconfig.Load(ctx, &cfg, kxconfig.NewFileSource(file)); err != nil {
				return err
			}
			if cfg.Media.IsEnabled() || cfg.Storage.NeedsScylla() || cfg.Auth.DevFixedCode != "" || !cfg.Client.EmailLoginEnabled() {
				return errors.New("expected the PostgreSQL demo configuration with media disabled, email enabled and no fixed code")
			}
			input, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), 75))
			if err != nil {
				return err
			}
			password := strings.TrimRight(string(input), "\r\n")
			if len(password) < 16 || len(password) > 72 || strings.ContainsAny(password, "\r\n") {
				return errors.New("expected a single password of 16-72 bytes")
			}
			if err = auth.ValidatePasswordStrength(password); err != nil {
				return err
			}
			hash, err := auth.HashPassword(password, cfg.Auth.BcryptCost)
			if err != nil {
				return err
			}
			pool, err := infra.NewPostgres(ctx, cfg.Postgres)
			if err != nil {
				return err
			}
			defer pool.Close()
			now := time.Now().UnixMilli()
			u := &model.User{Username: name, Nickname: name, Email: name + "@example.invalid", AccountType: sharedv1.AccountType_ACCOUNT_TYPE_USER, PasswordHash: hash, CreatedAt: now, UpdatedAt: now}
			if _, err = user.NewPGRepo(pool).Create(ctx, u); err != nil {
				return fmt.Errorf("create demo user: %w", err)
			}
			cmd.Println("Created", u.Email)
			return nil
		},
	}
	cmd.Flags().StringVar(&file, "config", "/etc/kerynex/server.yaml", "Server configuration")
	return cmd
}
