package message

import (
	"testing"

	"github.com/kerynex/kerynex-server/internal/domain/worker"
	"github.com/stretchr/testify/require"
)

func TestReminderClaims(t *testing.T) {
	s, ctx := privacyFixture(t)
	db := s.repo.pg
	_, err := db.Exec(ctx, `INSERT INTO users(id,username,account_type,created_at,updated_at) VALUES (1,'owner',1,1,1);
 INSERT INTO follow_ups(user_id,conversation_id,message_id,due_at,completed)
 SELECT 1,1,x,CASE WHEN x=258 THEN 0 WHEN x=259 THEN 253402300799999 ELSE 1 END,x=260 FROM generate_series(1,260)x`)
	require.NoError(t, err)
	type outcome struct {
		n   int64
		err error
	}
	ch := make(chan outcome, 4)
	for range 4 {
		go func() { n, e := worker.NotifyDue(ctx, db); ch <- outcome{n, e} }()
	}
	var total int64
	for range 4 {
		r := <-ch
		require.NoError(t, r.err)
		require.LessOrEqual(t, r.n, int64(128))
		total += r.n
	}
	require.EqualValues(t, 257, total)
	n, err := worker.NotifyDue(ctx, db)
	require.NoError(t, err)
	require.Zero(t, n)
	var pending int
	require.NoError(t, db.QueryRow(ctx, "SELECT count(*) FROM follow_ups WHERE NOT notified AND message_id>257").Scan(&pending))
	require.Equal(t, 3, pending)
}
