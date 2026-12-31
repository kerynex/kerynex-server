package media

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	"github.com/kerynex/kerynex-server/db/postgres"
	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-server/internal/model"
	"github.com/stretchr/testify/require"
)

func TestCapacityLifecycle(t *testing.T) {
	dsn := os.Getenv("KERYNEX_REACTION_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	ctx := t.Context()
	admin, err := pgxpool.New(ctx, dsn)
	require.NoError(t, err)
	defer admin.Close()
	name := "capacity_" + uuid.NewString()
	ident := pgx.Identifier{name}.Sanitize()
	_, err = admin.Exec(ctx, "CREATE DATABASE "+ident)
	require.NoError(t, err)
	defer func() { _, err := admin.Exec(ctx, "DROP DATABASE "+ident); require.NoError(t, err) }()
	cfg := admin.Config()
	cfg.ConnConfig.Database = name
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	defer pool.Close()
	_, err = postgres.Migrate(ctx, pool)
	require.NoError(t, err)
	r := NewPGRepo(pool)
	limits := config.MediaLimits{QuotaBytes: 4 * maxFileSize}
	var wg sync.WaitGroup
	results := make(chan error, 32)
	for range cap(results) {
		wg.Go(func() { results <- r.track(ctx, "local", uuid.NewString(), "private/test", 0, maxFileSize, limits) })
	}
	wg.Wait()
	close(results)
	var ok int
	for err := range results {
		if err == nil {
			ok++
		} else {
			require.ErrorIs(t, err, kxerr.ErrMediaRateLimited)
		}
	}
	require.Equal(t, 2, ok)
	check := func(used, pending int64) {
		t.Helper()
		var u, p int64
		require.NoError(t, pool.QueryRow(ctx, "SELECT committed,reserved FROM media_capacity").Scan(&u, &p))
		require.Equal(t, used, u)
		require.Equal(t, pending, p)
	}
	check(0, 4*maxFileSize)
	var id string
	require.NoError(t, pool.QueryRow(ctx, "SELECT file_id FROM media_cleanup LIMIT 1").Scan(&id))
	var user int32
	require.NoError(t, pool.QueryRow(ctx, "INSERT INTO users (username,account_type,created_at,updated_at) VALUES ('quota',1,1,1) RETURNING id").Scan(&user))
	require.NoError(t, r.Create(ctx, &model.File{FileID: id, UploaderID: user, Size: maxFileSize, CreatedAt: time.Now().UnixMilli()}))
	check(maxFileSize, 3*maxFileSize)
	run := func(fail bool) {
		t.Helper()
		_, err = pool.Exec(ctx, "UPDATE media_cleanup SET due_at=now()")
		require.NoError(t, err)
		for {
			more, err := r.cleanupOne(ctx, "local", func(context.Context, string, string, bool) error {
				if fail {
					return errors.New("simulated outage")
				}
				return nil
			})
			require.NoError(t, err)
			if !more {
				break
			}
		}
	}
	run(true)
	check(maxFileSize, 3*maxFileSize)
	run(false)
	check(maxFileSize, 0)
	_, err = pool.Exec(ctx, "UPDATE files SET created_at=0")
	require.NoError(t, err)
	run(false)
	check(0, 0)
	err = r.track(ctx, "local", id, "private/test", 0, 1, config.MediaLimits{MinFreeBytes: 1 << 60, DiskPath: t.TempDir()})
	require.ErrorIs(t, err, kxerr.ErrMediaRateLimited)
	check(0, 0)
}
