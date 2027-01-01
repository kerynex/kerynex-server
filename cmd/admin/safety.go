package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-server/internal/infra"
	"github.com/kerynex/kerynex-server/internal/storage"
	"github.com/kerynex/kerynex-x/kxconfig"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protojson"
)

// No public moderation endpoint. Operators need database access and an explicit case ID.
func safetyCmd() *cobra.Command {
	var file string
	var summary, notify bool
	cmd := &cobra.Command{Use: "cases [ID [inspect|resolve|dismiss|restrict|restore|overturn]]", Short: "List open cases, inspect one, or read a private reply from stdin", Args: cobra.MaximumNArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
		defer cancel()
		var cfg config.ServerConfig
		if err := kxconfig.Load(ctx, &cfg, kxconfig.NewFileSource(file)); err != nil {
			return err
		}
		pool, err := infra.NewPostgres(ctx, cfg.Postgres)
		if err != nil {
			return err
		}
		defer pool.Close()
		if summary || notify {
			if len(args) > 0 || (summary && notify) {
				return errors.New("use either --summary or --notify without a case ID")
			}
			return reviewSummary(ctx, pool, cfg.Verify.Email, notify, cmd.OutOrStdout())
		}
		var id int64
		if len(args) > 0 {
			id, err = strconv.ParseInt(args[0], 10, 64)
			if err != nil || id < 1 {
				return errors.New("invalid case ID")
			}
		}
		if len(args) < 2 {
			rows, err := pool.Query(ctx, `SELECT c.id,c.reason,c.status,CASE WHEN c.id=$1 THEN c.detail ELSE '' END,
 c.conversation_id,c.message_id,c.created_at,q.review_by,
 CASE WHEN c.id=$1 THEN r.case_id END
 FROM safety_cases c LEFT JOIN safety_review_queue q ON q.id=c.id
 LEFT JOIN sending_restrictions r ON r.user_id=c.reporter AND r.case_id=c.restriction_case_id
 WHERE c.id=$1 OR ($1=0 AND c.status='open') ORDER BY q.review_by,c.id LIMIT 100`, id)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var row struct {
					ID                     int64
					Reason, Status, Detail string
					Conversation, Message  int64
					CreatedAt              time.Time
					ReviewBy               *time.Time
					ActiveRestriction      *int64
				}
				if err = rows.Scan(&row.ID, &row.Reason, &row.Status, &row.Detail, &row.Conversation, &row.Message, &row.CreatedAt, &row.ReviewBy, &row.ActiveRestriction); err != nil {
					return err
				}
				if err = json.NewEncoder(cmd.OutOrStdout()).Encode(row); err != nil {
					return err
				}
			}
			return rows.Err()
		}
		if args[1] == "inspect" {
			var conv, mid int64
			var target int32
			if err = pool.QueryRow(ctx, "SELECT conversation_id,message_id,subject_id FROM safety_cases WHERE id=$1 AND message_id>0 AND status='open'", id).Scan(&conv, &mid, &target); err != nil {
				return err
			}
			stores, err := storage.Open(ctx, pool, cfg.Storage, cfg.Scylla)
			if err != nil {
				return err
			}
			defer stores.Close()
			msg, err := stores.Messages.GetMessage(ctx, conv, mid)
			if err != nil {
				return err
			}
			if msg == nil || msg.SenderId != target || msg.Body == nil || msg.Body.GetRecalled() != nil {
				return errors.New("reported message unavailable")
			}
			if _, err = pool.Exec(ctx, "INSERT INTO safety_actions(case_id,subject_id,action) VALUES($1,$2,'inspect')", id, target); err != nil {
				return err
			}
			data, err := protojson.Marshal(msg.Body)
			if err != nil {
				return err
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(struct {
				UpdatedAt int64
				Body      json.RawMessage
			}{msg.GetUpdatedAt(), data})
		}
		status := map[string]string{"resolve": "resolved", "dismiss": "dismissed", "restrict": "restricted", "restore": "restored", "overturn": "resolved"}[args[1]]
		if status == "" {
			return errors.New("unknown action")
		}
		raw, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), 2001))
		reply := strings.TrimSpace(string(raw))
		if err != nil || reply == "" || len(raw) > 2000 {
			return errors.New("expected a reply of at most 2000 bytes on stdin")
		}
		tx, err := pool.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if args[1] == "overturn" {
			if err := overturnAppeal(ctx, tx, id, reply); err != nil {
				return err
			}
			return tx.Commit(ctx)
		}
		var target *int32
		err = tx.QueryRow(ctx, `UPDATE safety_cases SET response=$2,status=$3,closed_at=now()
 WHERE id=$1 AND (status='open' AND $3<>'restored' OR status='restricted' AND $3='restored') RETURNING subject_id`, id, reply, status).Scan(&target)
		if err != nil {
			return err
		}
		switch status {
		case "restricted":
			if target == nil {
				return errors.New("only reports can restrict sending")
			}
			var retired bool
			if err = tx.QueryRow(ctx, "SELECT retired FROM users WHERE id=$1 FOR UPDATE", *target).Scan(&retired); err != nil {
				return err
			}
			if retired {
				return errors.New("account retired; resolve or dismiss the report")
			}
			if _, err = tx.Exec(ctx, "INSERT INTO sending_restrictions VALUES($1,$2)", *target, id); err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, "DELETE FROM agent_grants WHERE owner_id=$1 OR agent_id=$1", *target); err != nil {
				return err
			}
		case "restored":
			if target == nil {
				return errors.New("missing restriction subject")
			}
			if err = clearRestriction(ctx, tx, id, *target); err != nil {
				return err
			}
		}
		if (status == "restricted" || status == "restored") && target != nil {
			if err = sendCaseNotice(ctx, tx, *target, status); err != nil {
				return err
			}
		}
		if _, err = tx.Exec(ctx, "INSERT INTO safety_actions(case_id,subject_id,action) VALUES($1,$2,$3)", id, target, status); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}}
	cmd.Flags().BoolVar(&summary, "summary", false, "Show queue counts without case data")
	cmd.Flags().BoolVar(&notify, "notify", false, "Send a rate-limited queue summary to KERYNEX_REVIEW_MAILBOX")
	cmd.Flags().StringVar(&file, "config", "configs/server.yaml", "Server configuration")
	return cmd
}
