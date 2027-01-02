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
	require.Equal(t, int64(11), version)
	version, err = Migrate(context.Background(), pool)
	require.NoError(t, err)
	require.Equal(t, int64(11), version)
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
	follow, err := os.ReadFile("migrations/000011_follow_ups.down.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(follow))
	require.NoError(t, err)
	chat, err := os.ReadFile("migrations/000010_chat.down.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(chat))
	require.NoError(t, err)
	activity, err := os.ReadFile("migrations/000009_activity.down.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(activity))
	require.NoError(t, err)
	review, err := os.ReadFile("migrations/000008_case_review.down.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(review))
	require.NoError(t, err)
	receipts, err := os.ReadFile("migrations/000007_deletion_receipts.down.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(receipts))
	require.NoError(t, err)
	memories, err := os.ReadFile("migrations/000006_memories.down.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(memories))
	require.NoError(t, err)
	tasks, err := os.ReadFile("migrations/000005_tasks.down.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(tasks))
	require.NoError(t, err)
	erase, err := os.ReadFile("migrations/000004_erasure.down.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(erase))
	require.NoError(t, err)
	safety, err := os.ReadFile("migrations/000003_safety.down.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(safety))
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
	follow, err := os.ReadFile("migrations/000011_follow_ups.down.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(follow))
	require.NoError(t, err)
	chat, err := os.ReadFile("migrations/000010_chat.down.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(chat))
	require.NoError(t, err)
	activity, err := os.ReadFile("migrations/000009_activity.down.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(activity))
	require.NoError(t, err)
	review, err := os.ReadFile("migrations/000008_case_review.down.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(review))
	require.NoError(t, err)
	receipts, err := os.ReadFile("migrations/000007_deletion_receipts.down.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(receipts))
	require.NoError(t, err)
	memories, err := os.ReadFile("migrations/000006_memories.down.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(memories))
	require.NoError(t, err)
	tasks, err := os.ReadFile("migrations/000005_tasks.down.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(tasks))
	require.NoError(t, err)
	erase, err := os.ReadFile("migrations/000004_erasure.down.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(erase))
	require.NoError(t, err)
	safety, err := os.ReadFile("migrations/000003_safety.down.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(safety))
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

func TestThreadMigration(t *testing.T) {
	pool := migrationTestPool(t)
	ctx := t.Context()
	initSQL, err := os.ReadFile("migrations/000001_init.up.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(initSQL))
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `CREATE TABLE schema_migrations(version bigint PRIMARY KEY,dirty boolean NOT NULL);
    INSERT INTO schema_migrations VALUES(1,false);
    INSERT INTO messages(conversation_id,message_id,client_message_id,sender_id,msg_type,body,status,reply_to_message_id,metadata,updated_at,edited,created_at)
    SELECT conv,id,id,42,1,''::bytea,0,parent,'{}',0,false,1 FROM (VALUES(1,101,0),(1,102,101),(1,104,102),(2,102,0),(2,104,102)) AS links(conv,id,parent)`)
	require.NoError(t, err)
	v, err := Migrate(ctx, pool)
	require.NoError(t, err)
	require.Equal(t, int64(11), v)
	var roots []int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT array_agg(thread_root_id ORDER BY conversation_id) FROM messages WHERE message_id=104`).Scan(&roots))
	require.Equal(t, []int64{101, 102}, roots)
	down, err := os.ReadFile("migrations/000002_threads.down.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(down))
	require.NoError(t, err)
	var parent int64
	require.NoError(t, pool.QueryRow(ctx, "SELECT reply_to_message_id FROM messages WHERE conversation_id=1 AND message_id=104").Scan(&parent))
	require.Equal(t, int64(102), parent)
}
