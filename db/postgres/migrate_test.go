package postgres

import (
	"context"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"os"
	"testing"
	"time"
)

func migrationTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("KERYNEX_REACTION_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set KERYNEX_REACTION_TEST_POSTGRES for isolated migration tests")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, dsn)
	require.NoError(t, err)
	name := fmt.Sprintf("kerynex_migration_test_%d", time.Now().UnixNano())
	_, err = admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize())
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = admin.Exec(ctx, "DROP DATABASE "+pgx.Identifier{name}.Sanitize()); admin.Close() })
	cfg, err := pgxpool.ParseConfig(dsn)
	require.NoError(t, err)
	cfg.ConnConfig.Database = name
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	return pool
}

func TestMigrateFreshAndRepeat(t *testing.T) {
	pool := migrationTestPool(t)
	version, err := Migrate(context.Background(), pool)
	require.NoError(t, err)
	require.Equal(t, int64(1), version)
	version, err = Migrate(context.Background(), pool)
	require.NoError(t, err)
	require.Equal(t, int64(1), version)
	var exists bool
	require.NoError(t, pool.QueryRow(context.Background(), "SELECT to_regclass('message_reactions') IS NOT NULL").Scan(&exists))
	require.True(t, exists)
}

func TestRejectUntrackedDatabase(t *testing.T) {
	pool := migrationTestPool(t)
	_, err := pool.Exec(t.Context(), "CREATE TABLE users (id int)")
	require.NoError(t, err)
	_, err = Migrate(t.Context(), pool)
	require.ErrorContains(t, err, "untracked")
}

func TestRejectIncompleteDatabase(t *testing.T) {
	pool := migrationTestPool(t)
	_, err := Migrate(t.Context(), pool)
	require.NoError(t, err)
	_, err = pool.Exec(t.Context(), "DROP TABLE message_sequences")
	require.NoError(t, err)
	_, err = Migrate(t.Context(), pool)
	require.ErrorContains(t, err, "incomplete database schema")
}

func TestRejectDirtyDatabase(t *testing.T) {
	pool := migrationTestPool(t)
	_, err := Migrate(t.Context(), pool)
	require.NoError(t, err)
	_, err = pool.Exec(t.Context(), "UPDATE schema_migrations SET dirty=true")
	require.NoError(t, err)
	_, err = Migrate(t.Context(), pool)
	require.ErrorContains(t, err, "dirty")
}

func TestActiveBudgetPreventsRollback(t *testing.T) {
	pool := migrationTestPool(t)
	ctx := t.Context()
	_, err := Migrate(ctx, pool)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "INSERT INTO verification_budgets(scope,subject,used,expires_at) VALUES('global',decode(repeat('00',32),'hex'),11,now()+interval '1 hour')")
	require.NoError(t, err)
	down, err := os.ReadFile("migrations/000001_init.down.sql")
	require.NoError(t, err)
	conn, err := pool.Acquire(ctx)
	require.NoError(t, err)
	defer conn.Release()
	_, err = conn.Exec(ctx, string(down))
	require.ErrorContains(t, err, "active verification budgets")
	_, err = conn.Exec(ctx, "ROLLBACK")
	require.NoError(t, err)
	var used int
	require.NoError(t, conn.QueryRow(ctx, "SELECT used FROM verification_budgets").Scan(&used))
	require.Equal(t, 11, used)
}

func TestSequenceRollbackRequiresDrainedPreview(t *testing.T) {
	pool := migrationTestPool(t)
	ctx := t.Context()
	_, err := Migrate(ctx, pool)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "INSERT INTO message_sequences VALUES(42,9)")
	require.NoError(t, err)
	down, err := os.ReadFile("migrations/000001_init.down.sql")
	require.NoError(t, err)
	conn, err := pool.Acquire(ctx)
	require.NoError(t, err)
	defer conn.Release()
	_, err = conn.Exec(ctx, string(down))
	require.ErrorContains(t, err, "outstanding message reservations")
	_, err = conn.Exec(ctx, "ROLLBACK")
	require.NoError(t, err)
	_, err = conn.Exec(ctx, "INSERT INTO conversations(id,type,last_message_id,created_at) VALUES(42,2,9,1)")
	require.NoError(t, err)
	_, err = conn.Exec(ctx, string(down))
	require.NoError(t, err)
}
