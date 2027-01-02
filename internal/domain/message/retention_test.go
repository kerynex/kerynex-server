package message

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/kerynex/kerynex-server/internal/domain/user"
	"github.com/stretchr/testify/require"
)

func privacyFixture(t *testing.T) (*Service, context.Context) {
	t.Helper()
	s, ctx := reactionTestService(t)
	pool := s.repo.pg
	for _, name := range []string{"000002_threads", "000003_safety", "000004_erasure", "000005_tasks", "000006_memories", "000007_deletion_receipts", "000008_case_review", "000009_activity", "000010_chat", "000011_follow_ups"} {
		sql, err := os.ReadFile("../../../db/postgres/migrations/" + name + ".up.sql")
		require.NoError(t, err)
		_, err = pool.Exec(ctx, string(sql))
		require.NoError(t, err)
	}
	return s, ctx
}

func TestCaseRetention(t *testing.T) {
	s, ctx := privacyFixture(t)
	pool := s.repo.pg
	_, err := pool.Exec(ctx, `
 INSERT INTO users(id,username,account_type,created_at,updated_at) VALUES (1,'subject',1,1,1);
 INSERT INTO safety_cases(id,reason,detail,status,closed_at) VALUES
 (1,'abuse','','restricted',now()-interval '31 days'),
 (2,'web_support','','resolved',now()-interval '31 days'),
 (3,'support','','resolved',now()),
 (4,'support','','open',NULL);
 INSERT INTO sending_restrictions VALUES (1,1)`)
	require.NoError(t, err)
	for _, id := range []int64{2, 1} {
		var deleted int64
		require.NoError(t, pool.QueryRow(ctx, pruneCases+" RETURNING id").Scan(&deleted))
		require.Equal(t, id, deleted)
		_, err = pool.Exec(ctx, "DELETE FROM sending_restrictions WHERE user_id=1")
		require.NoError(t, err)
	}
	res, err := pool.Exec(ctx, pruneCases)
	require.NoError(t, err)
	require.Zero(t, res.RowsAffected())

	// A notice shares the restricted status but is not the enforcing case.
	_, err = pool.Exec(ctx, `
 INSERT INTO users(id,username,account_type,created_at,updated_at) VALUES (2,'second',1,1,1);
 INSERT INTO safety_cases(id,reporter,reason,detail,status,closed_at) VALUES
 (5,1,'abuse','private details','restricted',now()),
 (6,1,'moderation_notice','','restricted',now());
 INSERT INTO scoped_memories(owner_id,conversation_id,agent_id,preference) VALUES (1,10,2,'private preference');
 INSERT INTO agent_tasks(id,owner_id,agent_id,conversation_id) VALUES(1,1,2,10);
 INSERT INTO task_events VALUES(1,1,1,'');
 INSERT INTO sandbox_posts VALUES(1,1,'receipt','sandbox/actions','private draft');
 INSERT INTO sending_restrictions VALUES (2,5)`)
	require.NoError(t, err)
	require.NoError(t, pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		_, err := user.ReplayRemoval(ctx, tx, user.Removal{ID: 1, CreatedAt: 1})
		return err
	}))
	var retained bool
	require.NoError(t, pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM agent_tasks UNION ALL SELECT 1 FROM task_events UNION ALL SELECT 1 FROM sandbox_posts UNION ALL SELECT 1 FROM scoped_memories)").Scan(&retained))
	require.False(t, retained)
	var kept []int64
	require.NoError(t, pool.QueryRow(ctx, "SELECT array_agg(id ORDER BY id) FROM safety_cases WHERE id IN (5,6) AND reporter IS NULL AND detail=''").Scan(&kept))
	require.Equal(t, []int64{5}, kept)
	var notices int
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM safety_cases WHERE id=6").Scan(&notices))
	require.Zero(t, notices)
}
