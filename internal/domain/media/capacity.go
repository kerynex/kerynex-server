package media

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-x/kxlog"
)

// Match the eight-digit Content-Length threshold in the single-host proxy.
const largeFileBytes = 10_000_000

func (s *Service) ConfigureLimits(limits config.MediaLimits) {
	s.limits = limits
	if limits.LargeTransfers > 0 {
		s.promotions = make(chan struct{}, limits.LargeTransfers)
	}
}

func (r *PGRepo) track(ctx context.Context, store, id, key string, uid int32, size int64, limits config.MediaLimits) error {
	// Match the minimum accounting unit in the SQL triggers.
	charge := 2 * max(size, 16384)
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if uid > 0 {
			var active bool
			if err := tx.QueryRow(ctx, "SELECT NOT retired FROM users WHERE id=$1 FOR SHARE", uid).Scan(&active); err != nil {
				return err
			}
			if !active {
				return kxerr.ErrInvalidToken
			}
		}
		if limits.QuotaBytes > 0 || limits.MinFreeBytes > 0 {
			var used, reserved int64
			if err := tx.QueryRow(ctx, "SELECT committed,reserved FROM media_capacity WHERE singleton FOR UPDATE").Scan(&used, &reserved); err != nil {
				return err
			}
			if limits.QuotaBytes > 0 && limits.QuotaBytes-used-reserved < charge {
				kxlog.Warn("media quota reached")
				return kxerr.ErrMediaRateLimited
			}
			if limits.MinFreeBytes > 0 {
				free, err := availableBytes(limits.DiskPath)
				if err != nil {
					return fmt.Errorf("media storage check: %w", err)
				}
				// Pending authorizations may all write before the next sample.
				if free-limits.MinFreeBytes-reserved < charge {
					kxlog.Warn("media disk reserve reached")
					return kxerr.ErrMediaRateLimited
				}
			}
		}
		_, err := tx.Exec(ctx, `INSERT INTO media_cleanup(file_id,store,object_key,reserved_bytes,due_at,uploader_id)
 VALUES($1,$2,$3,$4,now()+interval '20 minutes',$5)`, id, store, key, charge, uid)
		return err
	})
}
