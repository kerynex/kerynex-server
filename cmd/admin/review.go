package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-server/internal/infra"
)

// Keep the reporter's case, the appeal reply and the subject's notice separate.
func overturnAppeal(ctx context.Context, tx pgx.Tx, id int64, reply string) error {
	var uid int32
	var report int64
	err := tx.QueryRow(ctx, `UPDATE safety_cases SET response=$2,status='resolved',closed_at=now()
 WHERE id=$1 AND status='open' AND reason IN ('support','web_support')
 AND reporter IS NOT NULL AND restriction_case_id IS NOT NULL RETURNING reporter,restriction_case_id`, id, reply).Scan(&uid, &report)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE safety_cases SET status='restored',closed_at=now(),
 response='Sending restored after review. / 复核后已恢复发送权限。'
 WHERE id=$1 AND subject_id=$2 AND status='restricted'`, report, uid)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("original restriction no longer active")
	}
	if err = clearRestriction(ctx, tx, report, uid); err != nil {
		return err
	}
	if err = sendCaseNotice(ctx, tx, uid, "restored"); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO safety_actions(case_id,subject_id,action)
 VALUES ($1,$2,'restored'),($3,$2,'overturned')`, report, uid, id)
	return err
}

func clearRestriction(ctx context.Context, tx pgx.Tx, id int64, uid int32) error {
	tag, err := tx.Exec(ctx, "DELETE FROM sending_restrictions WHERE case_id=$1 AND user_id=$2", id, uid)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("restriction changed, review the case again")
	}
	return nil
}

func sendCaseNotice(ctx context.Context, tx pgx.Tx, uid int32, status string) error {
	notice := "Sending restricted. Contact private support to appeal. / 发送已受限，可通过私密工单申诉。"
	if status == "restored" {
		notice = "Sending restored. / 已恢复发送权限。"
	}
	_, err := tx.Exec(ctx, `INSERT INTO safety_cases(reporter,reason,detail,status,response,closed_at)
 SELECT id,'moderation_notice','',$2,$3,now() FROM users WHERE id=$1 AND NOT retired AND account_type=1`, uid, status, notice)
	return err
}

type reviewCounts struct {
	Open, Urgent, DueSoon, Overdue int
}

func (c reviewCounts) severity() int {
	switch {
	case c.Overdue > 0:
		return 3
	case c.Urgent > 0 || c.DueSoon > 0:
		return 2
	case c.Open > 0:
		return 1
	default:
		return 0
	}
}

func reviewSummary(ctx context.Context, pool *pgxpool.Pool, cfg config.EmailDeliveryConfig, notify bool, out io.Writer) error {
	var mail infra.EmailProvider
	addr := os.Getenv("KERYNEX_REVIEW_MAILBOX")
	if notify {
		if addr == "" || (cfg.Provider != "smtp" && cfg.Provider != "ses") {
			return errors.New("configure a private review mailbox and SMTP or SES")
		}
		var err error
		mail, err = infra.NewEmailProvider(ctx, cfg)
		if err != nil {
			return err
		}
	}
	var counts reviewCounts
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var last int
		var recent bool
		// Only competing alert deliveries share this lock. Never lock user tickets during SMTP.
		if notify {
			if err := tx.QueryRow(ctx, `SELECT severity,COALESCE(sent_at>now()-interval '1 hour',false)
 FROM safety_alert_state WHERE singleton FOR UPDATE`).Scan(&last, &recent); err != nil {
				return err
			}
		}
		if err := tx.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE reason IN ('unsafe','abuse')),
 count(*) FILTER (WHERE review_by>now() AND review_by<=now()+interval '1 hour'),
 count(*) FILTER (WHERE review_by<=now()) FROM safety_review_queue`).Scan(&counts.Open, &counts.Urgent, &counts.DueSoon, &counts.Overdue); err != nil {
			return err
		}
		if !notify {
			return nil
		}
		level := counts.severity()
		if level == 0 {
			if last == 0 {
				return nil
			}
			_, err := tx.Exec(ctx, "UPDATE safety_alert_state SET severity=0,sent_at=NULL WHERE singleton")
			return err
		}
		if recent && level <= last {
			return nil
		}
		body := fmt.Sprintf("<p>Open %d · Urgent %d · Due within one hour %d · Overdue %d</p><p>Review the private queue with Kerynex admin.</p>", counts.Open, counts.Urgent, counts.DueSoon, counts.Overdue)
		if err := mail.SendEmail(ctx, addr, "Kerynex private review queue", body); err != nil {
			return errors.New("review notification failed")
		}
		_, err := tx.Exec(ctx, "UPDATE safety_alert_state SET severity=$1,sent_at=now() WHERE singleton", level)
		return err
	})
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(counts)
}
