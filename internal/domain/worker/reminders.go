package worker

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kerynex/kerynex-x/kxlog"
	"go.uber.org/zap"
)

// NotifyDue makes the row itself the durable inbox entry. A reschedule resets
// the flag under the same lock. No chat message, push payload or unread is emitted.
func NotifyDue(ctx context.Context, db *pgxpool.Pool) (int64, error) {
	tag, err := db.Exec(ctx, `WITH due AS (
 SELECT id FROM follow_ups WHERE due_at > 0 AND NOT notified AND NOT completed
 AND due_at <= floor(extract(epoch from statement_timestamp())*1000)::bigint
 ORDER BY due_at,id LIMIT 128 FOR UPDATE SKIP LOCKED)
 UPDATE follow_ups f SET notified=true FROM due WHERE due.id=f.id`)
	return tag.RowsAffected(), err
}

// RunReminders catches up after a restart and bounds each batch and query time.
func RunReminders(ctx context.Context, db *pgxpool.Pool) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			work, cancel := context.WithTimeout(ctx, 4*time.Second)
			n, err := NotifyDue(work, db)
			if err == nil {
				_, err = db.Exec(work, `DELETE FROM follow_up_receipts WHERE (user_id,request_id) IN
     (SELECT user_id,request_id FROM follow_up_receipts WHERE created_at<now()-interval '24 hours' ORDER BY created_at LIMIT 256)`)
			}
			cancel()
			if err != nil && ctx.Err() == nil {
				kxlog.Warn("reminder scan failed", zap.Error(err))
			}
			delay := 10 * time.Second
			if n == 128 {
				delay = 200 * time.Millisecond
			}
			timer.Reset(delay)
		}
	}
}
