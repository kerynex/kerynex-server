package message

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	"github.com/kerynex/kerynex-server/internal/storage"
	nats "github.com/kerynex/kerynex-server/pkg/proto/interservice/nats/v1"
	"github.com/kerynex/kerynex-x/kxlog"
)

type erasure struct {
	user                int32
	stage               string
	partition, position int64
}

// Keep the cursor durable. Work on one page at a time and retry partially
// completed pages after a crash. Never log message contents or mailbox data.
func (s *Service) RunErasure(ctx context.Context, stores *storage.Stores) {
	for ctx.Err() == nil {
		child, cancel := context.WithTimeout(ctx, 30*time.Second)
		worked, err := s.erasePage(child, stores)
		cancel()
		delay := 5 * time.Millisecond
		if !worked {
			delay = time.Second
		}
		if err != nil && ctx.Err() == nil {
			kxlog.Warn("account cleanup will retry")
			delay = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func (s *Service) erasePage(ctx context.Context, stores *storage.Stores) (bool, error) {
	tx, err := s.repo.pg.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var j erasure
	err = tx.QueryRow(ctx, `SELECT user_id,stage,partition_id,position_id FROM account_erasure
 WHERE completed_at IS NULL AND retry_at<=now() ORDER BY retry_at,user_id LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&j.user, &j.stage, &j.partition, &j.position)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err = s.processPage(ctx, stores, &j); err != nil {
		_, e := tx.Exec(ctx, "UPDATE account_erasure SET attempts=attempts+1,retry_at=now()+interval '30 seconds' WHERE user_id=$1", j.user)
		if e == nil {
			_ = tx.Commit(ctx)
		}
		return true, err
	}
	_, err = tx.Exec(ctx, `UPDATE account_erasure SET stage=$2,partition_id=$3,position_id=$4,
 retry_at=CASE WHEN $2='files' THEN now()+interval '5 seconds' ELSE now() END,
 completed_at=CASE WHEN $2='done' THEN now() END WHERE user_id=$1`, j.user, j.stage, j.partition, j.position)
	if err != nil {
		return true, err
	}
	return true, tx.Commit(ctx)
}

func (s *Service) processPage(ctx context.Context, stores *storage.Stores, j *erasure) error {
	const size = 128
	pg := s.repo.pg
	switch j.stage {
	case "messages":
		var conv int64
		err := pg.QueryRow(ctx, `SELECT COALESCE(min(id),0) FROM (
 SELECT COALESCE(min(conversation_id),0) id FROM message_sequences WHERE conversation_id>$1 OR (conversation_id=$1 AND $2::bigint>0)
 UNION ALL SELECT COALESCE(min(id),0) FROM conversations WHERE id>$1 OR (id=$1 AND $2::bigint>0)
 ) q WHERE id>0`, j.partition, j.position).Scan(&conv)
		if err != nil {
			return err
		}
		if conv == 0 {
			j.stage = "updates"
			j.partition = 0
			j.position = 0
			return stores.ErasePartition(ctx, j.user, 0)
		}
		batch, err := stores.Messages.History(ctx, 0, conv, storage.Window{After: j.position, Through: math.MaxInt64, Forward: true, Limit: size})
		if err != nil {
			return err
		}
		for _, m := range batch {
			if m.SenderId != j.user {
				continue
			}
			storage.Redact(m, time.Now().UnixMilli())
			if err = s.queueRecall(ctx, &nats.MessageEvent{ConversationId: conv, Envelope: m}); err != nil && !errors.Is(err, kxerr.ErrMessageAlreadyRecalled) {
				return err
			}
			if err = stores.Messages.UpsertMessage(ctx, m); err != nil {
				return err
			}
		}
		j.partition = conv
		j.position = 0
		if len(batch) == size {
			j.position = batch[len(batch)-1].MessageId
			return nil
		}
		return stores.ErasePartition(ctx, j.user, conv)
	case "updates":
		var uid int32
		err := pg.QueryRow(ctx, "SELECT COALESCE(min(id),0) FROM users WHERE NOT retired AND (id>$1 OR (id=$1 AND $2::bigint>0))", j.partition, j.position).Scan(&uid)
		if err != nil {
			return err
		}
		if uid == 0 {
			j.stage = "files"
			j.partition = 0
			j.position = 0
			return nil
		}
		batch, err := stores.Updates.GetDifference(ctx, uid, int32(j.position), size)
		if err != nil {
			return err
		}
		for _, u := range batch {
			if storage.ScrubUpdate(u, j.user) {
				if err = stores.RewriteUpdate(ctx, uid, u); err != nil {
					return err
				}
			}
		}
		j.partition = int64(uid)
		j.position = 0
		if len(batch) > size {
			j.position = int64(batch[len(batch)-1].Sn)
		}
	case "files":
		var pending bool
		if err := pg.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM files WHERE uploader_id=$1) OR EXISTS(SELECT 1 FROM media_cleanup WHERE uploader_id=$1)", j.user).Scan(&pending); err != nil {
			return err
		}
		if !pending {
			j.stage = "done"
		}
	}
	return nil
}
