package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-server/internal/domain/user"
	"github.com/kerynex/kerynex-server/internal/infra"
	"github.com/kerynex/kerynex-x/kxconfig"
	"github.com/spf13/cobra"
)

type ledger struct {
	Version  int
	Accounts []user.Removal
}

// Offline restore only. Input must be the separately protected latest ledger,
// never the one from the snapshot being restored.
func erasuresCmd() *cobra.Command {
	var configFile string
	var offline bool
	cmd := &cobra.Command{Use: "erasures export|replay", Short: "Export removal markers or reapply them to an offline recovery database", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		ctx, cancel := context.WithTimeout(cmd.Context(), 3*time.Minute)
		defer cancel()
		var cfg config.ServerConfig
		if err := kxconfig.Load(ctx, &cfg, kxconfig.NewFileSource(configFile)); err != nil {
			return err
		}
		pool, err := infra.NewPostgres(ctx, cfg.Postgres)
		if err != nil {
			return err
		}
		defer pool.Close()
		switch args[0] {
		case "export":
			rows, err := pool.Query(ctx, "SELECT id,created_at FROM users WHERE retired ORDER BY id")
			if err != nil {
				return err
			}
			entries, err := pgx.CollectRows(rows, pgx.RowToStructByPos[user.Removal])
			if err != nil {
				return err
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(ledger{Version: 1, Accounts: entries})
		case "replay":
			if !offline {
				return errors.New("replay requires --offline on an isolated recovery database")
			}
			var data ledger
			dec := json.NewDecoder(cmd.InOrStdin())
			dec.DisallowUnknownFields()
			if dec.Decode(&data) != nil || data.Version != 1 || data.Accounts == nil || dec.Decode(new(any)) != io.EOF {
				return errors.New("invalid removal ledger")
			}
			var restored int
			err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
				var previous int32
				for _, entry := range data.Accounts {
					if entry.ID <= previous || entry.CreatedAt <= 0 {
						return errors.New("invalid removal marker")
					}
					previous = entry.ID
					changed, err := user.ReplayRemoval(ctx, tx, entry)
					if err != nil {
						return err
					}
					if changed {
						restored++
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Reapplied %d removals. Keep traffic offline until pending jobs finish.\n", restored)
			return err
		default:
			return errors.New("expected export or replay")
		}
	}}
	cmd.Flags().StringVar(&configFile, "config", "configs/server.yaml", "Server configuration")
	cmd.Flags().BoolVar(&offline, "offline", false, "Confirm the database is isolated from clients and writers")
	return cmd
}
