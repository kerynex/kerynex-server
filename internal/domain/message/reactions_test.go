package message

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/config"
	natsv1 "github.com/kerynex/kerynex-server/pkg/proto/interservice/nats/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func reactionTestService(t *testing.T) (*Service, context.Context) {
	t.Helper()
	dsn := os.Getenv("KERYNEX_REACTION_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set KERYNEX_REACTION_TEST_POSTGRES to run isolated PostgreSQL transaction tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	admin, err := pgxpool.New(ctx, dsn)
	require.NoError(t, err)
	schema := pgx.Identifier{fmt.Sprintf("reaction_test_%d", time.Now().UnixNano())}.Sanitize()
	_, err = admin.Exec(ctx, "CREATE SCHEMA "+schema)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); admin.Close() })
	cfg, err := pgxpool.ParseConfig(dsn)
	require.NoError(t, err)
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	migration, err := os.ReadFile("../../../db/postgres/migrations/000001_init.up.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(migration))
	require.NoError(t, err)
	return &Service{repo: &Repository{pg: pool}, reactions: (config.ClientConfig{}).ReactionSettings()}, ctx
}

func TestReactionTransactions(t *testing.T) {
	s, ctx := reactionTestService(t)
	msg := &sharedv1.MessageEnvelope{ConversationId: 1<<32 | 2, MessageId: 1, SenderId: 1}
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for range 16 {
		wg.Go(func() { _, err := s.persistReaction(ctx, 2, msg, "👍", true); errs <- err })
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	views, err := reactionViews(ctx, s.repo.pg, 2, msg.ConversationId, []int64{1, 99})
	require.NoError(t, err)
	require.Equal(t, int64(1), views[1].State.Revision)
	require.Equal(t, int32(1), views[1].State.Counts[0].Count)
	require.Equal(t, []string{"👍"}, views[1].SelectedEmojis)
	require.Empty(t, views[99].State.Counts)
	var tasks int
	require.NoError(t, s.repo.pg.QueryRow(ctx, "SELECT COUNT(*) FROM message_reaction_outbox").Scan(&tasks))
	require.Equal(t, 2, tasks)
	var payload []byte
	require.NoError(t, s.repo.pg.QueryRow(ctx, "SELECT payload FROM message_reaction_outbox ORDER BY id LIMIT 1").Scan(&payload))
	event := &sharedv1.SnUpdate{}
	require.NoError(t, proto.Unmarshal(payload, event))
	require.Equal(t, []string{"👍"}, event.GetMessageReactionsChanged().ActorSelectedEmojis)

	_, err = s.persistReaction(ctx, 2, msg, "❤️", true)
	require.NoError(t, err)
	_, err = s.persistReaction(ctx, 2, msg, "😂", true)
	require.NoError(t, err)
	_, err = s.persistReaction(ctx, 2, msg, "🎉", true)
	require.ErrorIs(t, err, kxerr.ErrReactionLimit)
	view, err := s.persistReaction(ctx, 2, msg, "👍", false)
	require.NoError(t, err)
	require.Equal(t, int64(4), view.State.Revision)
	view, err = s.persistReaction(ctx, 2, msg, "👍", false)
	require.NoError(t, err)
	require.Equal(t, int64(4), view.State.Revision)
	require.Len(t, view.SelectedEmojis, 2)
	require.NoError(t, s.queueRecall(ctx, &natsv1.MessageEvent{Envelope: msg}))
	// Load the user erasure policy used by the visibility check.
	for _, name := range []string{"000002_threads", "000003_safety"} {
		sql, e := os.ReadFile("../../../db/postgres/migrations/" + name + ".up.sql")
		require.NoError(t, e)
		_, e = s.repo.pg.Exec(ctx, string(sql))
		require.NoError(t, e)
	}
	stale := proto.Clone(msg).(*sharedv1.MessageEnvelope)
	stale.Body = &sharedv1.MessageBody{Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: "private"}}}
	unrelated := proto.Clone(stale).(*sharedv1.MessageEnvelope)
	unrelated.ConversationId++
	require.NoError(t, s.repo.RedactUnavailable(ctx, []*sharedv1.MessageEnvelope{stale, unrelated}))
	require.NotNil(t, stale.Body.GetRecalled())
	require.Equal(t, "private", unrelated.Body.GetText().Text)
	require.ErrorIs(t, s.queueRecall(ctx, &natsv1.MessageEvent{Envelope: msg}), kxerr.ErrMessageAlreadyRecalled)
	_, err = s.persistReaction(ctx, 2, msg, "👍", true)
	require.ErrorIs(t, err, kxerr.ErrMessageAlreadyRecalled)
	views, err = reactionViews(ctx, s.repo.pg, 2, msg.ConversationId, []int64{1})
	require.NoError(t, err)
	require.Empty(t, views[1].State.Counts)
	require.Empty(t, views[1].SelectedEmojis)
	require.Equal(t, int64(5), views[1].State.Revision)
	require.NoError(t, s.repo.pg.QueryRow(ctx, "SELECT COUNT(*) FROM message_reaction_outbox WHERE is_message").Scan(&tasks))
	require.Equal(t, 1, tasks)
}

func setupReactionGroup(t *testing.T, ctx context.Context, s *Service) *sharedv1.MessageEnvelope {
	t.Helper()
	_, err := s.repo.pg.Exec(ctx, `
        INSERT INTO users(id,username,account_type,created_at,updated_at)
        VALUES (1,'owner',1,1,1),(2,'member',1,1,1);
        INSERT INTO groups(id,name,owner_id,created_at,updated_at) VALUES (123,'group',1,1,1);
        INSERT INTO group_members(group_id,user_id,member_type,joined_at)
        VALUES (123,1,1,1),(123,2,1,1)`)
	require.NoError(t, err)
	return &sharedv1.MessageEnvelope{ConversationId: 123, MessageId: 1, SenderId: 1}
}

func TestGroupReactionMembership(t *testing.T) {
	s, ctx := reactionTestService(t)
	msg := setupReactionGroup(t, ctx, s)
	_, err := s.persistReaction(ctx, 2, msg, "👍", true)
	require.NoError(t, err)
	var recipients []int32
	require.NoError(t, s.repo.pg.QueryRow(ctx, `SELECT array_agg(user_id ORDER BY user_id)
        FROM message_reaction_outbox WHERE conversation_id=123`).Scan(&recipients))
	require.Equal(t, []int32{1, 2}, recipients)

	// Simulate a departure between reading the message and starting the write.
	_, err = s.repo.pg.Exec(ctx, "DELETE FROM group_members WHERE user_id=2")
	require.NoError(t, err)
	_, err = s.persistReaction(ctx, 2, msg, "👍", false)
	require.ErrorIs(t, err, kxerr.ErrNotConversationMember)
	_, err = s.repo.pg.Exec(ctx, "UPDATE groups SET status=2 WHERE id=123")
	require.NoError(t, err)
	_, err = s.persistReaction(ctx, 1, msg, "👍", true)
	require.ErrorIs(t, err, kxerr.ErrNotConversationMember)
	var count int
	require.NoError(t, s.repo.pg.QueryRow(ctx, "SELECT COUNT(*) FROM message_reactions").Scan(&count))
	require.Equal(t, 1, count)
	require.NoError(t, s.repo.pg.QueryRow(ctx, "SELECT COUNT(*) FROM message_reaction_outbox").Scan(&count))
	require.Equal(t, 2, count)
}

func TestReactionFanoutFailureRollsBack(t *testing.T) {
	s, ctx := reactionTestService(t)
	msg := setupReactionGroup(t, ctx, s)
	// Reject one recipient after the reaction rows have been written.
	_, err := s.repo.pg.Exec(ctx, "ALTER TABLE message_reaction_outbox ADD CONSTRAINT reject_member CHECK(user_id <> 2)")
	require.NoError(t, err)
	_, err = s.persistReaction(ctx, 1, msg, "👍", true)
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	require.Equal(t, "reject_member", pgErr.ConstraintName)
	var count int
	require.NoError(t, s.repo.pg.QueryRow(ctx, `SELECT
        (SELECT COUNT(*) FROM message_reaction_state) +
        (SELECT COUNT(*) FROM message_reactions) +
        (SELECT COUNT(*) FROM message_reaction_outbox)`).Scan(&count))
	require.Zero(t, count)
}
