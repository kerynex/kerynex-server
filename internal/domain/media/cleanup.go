package media

import (
	"context"
	"errors"
	"time"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/jackc/pgx/v5"
	"github.com/kerynex/kerynex-x/kxlog"
	"github.com/minio/minio-go/v7"
)

func (s *Service) storeID() string {
	if s.oss != nil {
		return "oss:" + s.bucket
	}
	return "s3:" + s.minio.EndpointURL().Host + "/" + s.bucket
}

// Drain full batches without waiting for another idle interval. Use a
// single worker so deletion cannot occupy the whole application pool.
func (s *Service) RunCleanup(ctx context.Context) {
	for ctx.Err() == nil {
		delay := 15 * time.Second
		const batchSize = 100
		for i := 0; i < batchSize && ctx.Err() == nil; i++ {
			run, cancel := context.WithTimeout(ctx, 45*time.Second)
			more, err := s.files.cleanupOne(run, s.storeID(), s.removeObjects)
			cancel()
			if err != nil {
				if ctx.Err() == nil {
					kxlog.Warn("media cleanup will retry")
				}
				break
			}
			if !more {
				break
			}
			if i+1 == batchSize {
				delay = 100 * time.Millisecond
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

type removeObjects func(ctx context.Context, id, key string, keep bool) error

func (r *PGRepo) cleanupOne(ctx context.Context, store string, remove removeObjects) (bool, error) {
	pool := r.pool
	tx, err := pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var id, key string
	var pending bool
	err = tx.QueryRow(ctx, `SELECT file_id,object_key,reserved_bytes>0 FROM media_cleanup WHERE store=$1 AND due_at<=now()
 ORDER BY due_at LIMIT 1 FOR UPDATE SKIP LOCKED`, store).Scan(&id, &key, &pending)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// Clear the staging copy after the 15-minute session, independently of
	// the 25-hour grace period for attaching the completed file to a message.
	var public string
	var retired bool
	var retainUntil time.Time
	err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM users WHERE id=uploader_id AND retired),public_url,to_timestamp(created_at/1000.0)+interval '25 hours' FROM files WHERE file_id=$1 FOR UPDATE", id).Scan(&retired, &public, &retainUntil)
	exists := err == nil
	if !exists && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	inGrace := exists && !retired && time.Now().Before(retainUntil)
	keep := inGrace
	if exists && !retired && !inGrace {
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM media_links l LEFT JOIN message_reaction_state r
 USING(conversation_id,message_id) WHERE l.file_id=$1 AND NOT coalesce(r.closed,false))
 OR ($2::text<>'' AND (EXISTS(SELECT 1 FROM users WHERE avatar_url=$2) OR EXISTS(SELECT 1 FROM groups WHERE avatar_url=$2)))`, id, public).Scan(&keep)
		if err != nil {
			return false, err
		}
	}
	retry := func() (bool, error) {
		_, err := tx.Exec(ctx, "UPDATE media_cleanup SET attempts=attempts+1,due_at=now()+interval '15 minutes' WHERE file_id=$1", id)
		if err != nil {
			return false, err
		}
		kxlog.Warn("object cleanup deferred")
		return true, tx.Commit(ctx)
	}
	if pending || !keep {
		// Leave time to persist backoff even if the object store times out.
		op, cancel := context.WithTimeout(ctx, 35*time.Second)
		err = remove(op, id, key, keep)
		cancel()
		if err != nil {
			return retry()
		}
	}
	if keep {
		if !inGrace {
			retainUntil = time.Now().Add(7 * 24 * time.Hour)
		}
		_, err = tx.Exec(ctx, "UPDATE media_cleanup SET due_at=$2,attempts=0,reserved_bytes=0 WHERE file_id=$1", id, retainUntil)
		if err != nil {
			return false, err
		}
		return true, tx.Commit(ctx)
	}
	for _, table := range []string{"media_links", "files", "media_cleanup"} {
		if _, err = tx.Exec(ctx, "DELETE FROM "+table+" WHERE file_id=$1", id); err != nil {
			return false, err
		}
	}
	return true, tx.Commit(ctx)
}

func (s *Service) removeObjects(ctx context.Context, id, key string, keep bool) error {
	var err error
	if s.oss != nil {
		if _, err = s.oss.internal.DeleteObject(ctx, &oss.DeleteObjectRequest{Bucket: &s.bucket, Key: oss.Ptr(staging + id)}); err != nil {
			return err
		}
	} else {
		if err = s.minio.RemoveObject(ctx, s.bucket, staging+id, minio.RemoveObjectOptions{}); err != nil {
			return err
		}
	}

	if keep {
		return nil
	}
	if s.oss != nil {
		_, err = s.oss.internal.DeleteObject(ctx, &oss.DeleteObjectRequest{Bucket: &s.bucket, Key: &key})
	} else {
		err = s.minio.RemoveObject(ctx, s.bucket, key, minio.RemoveObjectOptions{})
	}
	return err
}
