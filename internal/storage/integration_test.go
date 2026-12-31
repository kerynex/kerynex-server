//go:build storageintegration

package storage_test

import (
	"context"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-server/internal/domain/message"
	domainsync "github.com/kerynex/kerynex-server/internal/domain/sync"
	"github.com/kerynex/kerynex-server/internal/infra"
	"github.com/kerynex/kerynex-server/internal/storage"
	"github.com/kerynex/kerynex-x/kxconfig"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

// Use a disposable database and keyspace. Fixtures intentionally survive
// the test so the physical destination of each write can be inspected.
func openStore(t testing.TB) *storage.Stores {
	stores, _ := openPool(t)
	return stores
}

func openPool(t testing.TB) (*storage.Stores, *pgxpool.Pool) {
	t.Helper()
	path := os.Getenv("KERYNEX_STORAGE_TEST_CONFIG")
	if path == "" {
		t.Fatal("set KERYNEX_STORAGE_TEST_CONFIG to a dedicated test sync config")
	}
	var cfg config.SyncConfig
	require.NoError(t, kxconfig.Load(t.Context(), &cfg, kxconfig.NewFileSource(path)))
	pool, err := infra.NewPostgres(t.Context(), cfg.Postgres)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	stores, err := storage.Open(t.Context(), pool, cfg.Storage, cfg.Scylla)
	require.NoError(t, err)
	t.Cleanup(stores.Close)
	return stores, pool
}

func envelope(conv, id int64, text string) *sharedv1.MessageEnvelope {
	return &sharedv1.MessageEnvelope{ConversationId: conv, MessageId: id, SenderId: 42, ClientMessageId: id,
		Body:      &sharedv1.MessageBody{Type: sharedv1.MessageType_MESSAGE_TYPE_TEXT, Content: &sharedv1.MessageBody_Text{Text: &sharedv1.TextContent{Text: text}}},
		CreatedAt: 1700000000000 + id, Metadata: map[string]string{"kind": "text"}}
}

func updateBody(sn int32, m *sharedv1.MessageEnvelope) ([]byte, error) {
	return proto.Marshal(&sharedv1.SnUpdate{Sn: sn, Update: &sharedv1.SnUpdate_MessageEnvelope{MessageEnvelope: m}})
}

func TestStorageContract(t *testing.T) {
	s := openStore(t)
	ctx := t.Context()
	conv := time.Now().UnixNano()
	user := int32(1_000_000_000 + conv%900_000_000)
	m := envelope(conv, 2, "hello")
	m.ReplyTo = &sharedv1.ReplyContext{MessageId: 1}
	m.ThreadRootId = proto.Int64(1)
	missing, err := s.Messages.GetMessage(ctx, conv, 2)
	require.NoError(t, err)
	require.Nil(t, missing)
	for _, text := range []string{"hello", "edited"} {
		if text == "edited" {
			m.Edited = true
			m.UpdatedAt = proto.Int64(m.CreatedAt + 1)
			m.Body.GetText().Text = text
		}
		for range 2 {
			require.NoError(t, s.Messages.UpsertMessage(ctx, m))
		}
		got, err := s.Messages.GetMessage(ctx, conv, 2)
		require.NoError(t, err)
		require.True(t, proto.Equal(m, got))
	}
	for range 2 {
		_, err := s.Messages.DeleteUserMessages(ctx, user, conv, []int64{2, 2})
		require.NoError(t, err)
	}
	w := storage.Window{After: 0, Through: 2, Limit: 10}
	hidden, err := s.Messages.History(ctx, user, conv, w)
	require.NoError(t, err)
	require.Empty(t, hidden)
	visible, err := s.Messages.History(ctx, user+1, conv, w)
	require.NoError(t, err)
	require.Len(t, visible, 1)
	log := domainsync.NewUpdateRepo(s.Updates)
	for n := int32(1); n <= 4; n++ {
		u := &sharedv1.SnUpdate{Update: &sharedv1.SnUpdate_MessageEnvelope{MessageEnvelope: m}}
		require.NoError(t, log.Append(ctx, user, u))
		require.Equal(t, n, u.Sn)
		ok, err := s.Updates.InsertUpdate(ctx, user, n, []byte{1})
		require.NoError(t, err)
		require.False(t, ok)
	}
	reopened := openStore(t)
	next := &sharedv1.SnUpdate{Update: &sharedv1.SnUpdate_MessageEnvelope{MessageEnvelope: m}}
	require.NoError(t, domainsync.NewUpdateRepo(reopened.Updates).Append(ctx, user, next))
	require.Equal(t, int32(5), next.Sn)
	service := domainsync.NewSyncService(reopened.Updates, nil, 100, 2)
	diff, sn, more, reset, err := service.GetDifference(ctx, user, 1)
	require.NoError(t, err)
	require.True(t, more)
	require.False(t, reset)
	require.Equal(t, int32(3), sn)
	require.Len(t, diff, 2)
	require.Equal(t, int32(2), diff[0].Sn)
	require.True(t, proto.Equal(m, diff[0].GetMessageEnvelope()))
}

// BenchmarkStorage exercises the actual stores including protobuf conversion.
// Use a fixed iteration count to bound the sample buffer and fixture size.
func BenchmarkStorage(b *testing.B) {
	s := openStore(b)
	ctx := b.Context()
	const keys = 64
	const page = 50
	text := strings.Repeat("x", 512)
	base := time.Now().UnixNano()
	uid := int32(1_000_000_000 + base%900_000_000)
	write := func(ctx context.Context, i int, update bool) error {
		id := int64(i/keys + 1)
		m := envelope(base+int64(i%keys), id, text)
		if !update {
			return s.Messages.UpsertMessage(ctx, m)
		}
		if id < 1 || id > math.MaxInt32 {
			return fmt.Errorf("benchmark sequence out of range")
		}
		data, err := updateBody(int32(id), m)
		if err != nil {
			return err
		}
		_, err = s.Updates.InsertUpdate(ctx, uid+int32(i%keys), int32(id), data)
		return err
	}
	const seed = keys * 128
	for i := range seed {
		require.NoError(b, write(ctx, i, false))
		require.NoError(b, write(ctx, i, true))
	}
	for _, op := range []string{"Message", "Update", "History50", "Difference50"} {
		next := seed
		b.Run(op, func(b *testing.B) {
			offset := next
			next += b.N
			samples := make([]int64, b.N)
			var counter atomic.Int64
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					i := int(counter.Add(1) - 1)
					user := uid + int32(i%keys)
					conv := base + int64(i%keys)
					var err error
					start := time.Now()
					switch op {
					case "Message", "Update":
						err = write(ctx, offset+i, op == "Update")
					case "History50":
						var rows []*sharedv1.MessageEnvelope
						rows, err = s.Messages.History(ctx, user, conv, storage.Window{Through: int64(51 + i%70), Limit: page})
						if err == nil && len(rows) != page {
							err = fmt.Errorf("history returned %d rows", len(rows))
						}
					case "Difference50":
						var rows []*sharedv1.SnUpdate
						rows, err = s.Updates.GetDifference(ctx, user, int32(i%70), page-1)
						if err == nil && len(rows) != page {
							err = fmt.Errorf("difference returned %d rows", len(rows))
						}
					}
					samples[i] = time.Since(start).Nanoseconds()
					if err != nil {
						b.Error(err)
						return
					}
				}
			})
			b.StopTimer()
			slices.Sort(samples)
			b.ReportMetric(float64(samples[len(samples)/2])/1000, "p50-us")
			b.ReportMetric(float64(samples[len(samples)*95/100])/1000, "p95-us")
		})
	}
}

// Independent pools mimic separate API and sync processes, including a first
// allocation after an upgrade where history is newer than the preview.
func TestConcurrentWriters(t *testing.T) {
	ctx := t.Context()
	a, pa := openPool(t)
	b, pb := openPool(t)
	conv := time.Now().UnixNano()
	user := int32(1_000_000_000 + conv%900_000_000)
	require.NoError(t, a.Messages.UpsertMessage(ctx, envelope(conv, 7, "existing")))
	for _, change := range []string{"sender", "client"} {
		other := envelope(conv, 7, "conflicting")
		if change == "sender" {
			other.SenderId++
		} else {
			other.ClientMessageId++
		}
		require.Error(t, b.Messages.UpsertMessage(ctx, other))
	}
	original, err := a.Messages.GetMessage(ctx, conv, 7)
	require.NoError(t, err)
	require.Equal(t, "existing", original.GetBody().GetText().GetText())
	writers := []*message.Repository{message.NewRepository(a.Messages, nil, pa), message.NewRepository(b.Messages, nil, pb)}
	logs := []*domainsync.UpdateRepo{domainsync.NewUpdateRepo(a.Updates), domainsync.NewUpdateRepo(b.Updates)}
	const count = 16
	type result struct {
		id  int64
		sn  int32
		err error
	}
	results := make(chan result, count)
	for i := range count {
		go func() {
			id, err := writers[i%2].AllocateMessageID(ctx, conv)
			update := &sharedv1.SnUpdate{Update: &sharedv1.SnUpdate_MessageEnvelope{MessageEnvelope: envelope(conv, id, "parallel")}}
			if err == nil {
				err = logs[i%2].Append(ctx, user, update)
			}
			results <- result{id, update.Sn, err}
		}()
	}
	ids := map[int64]bool{}
	bySN := map[int32]int64{}
	for range count {
		res := <-results
		require.NoError(t, res.err)
		ids[res.id] = true
		bySN[res.sn] = res.id
	}
	require.Len(t, ids, count)
	require.Len(t, bySN, count)
	c, pc := openPool(t)
	next, err := message.NewRepository(c.Messages, nil, pc).AllocateMessageID(ctx, conv)
	require.NoError(t, err)
	require.Equal(t, int64(8+count), next)
	rows, err := c.Updates.GetDifference(ctx, user, 0, count)
	require.NoError(t, err)
	require.Len(t, rows, count)
	for i, row := range rows {
		require.True(t, ids[int64(i+8)])
		require.Equal(t, int32(i+1), row.Sn)
		require.Equal(t, bySN[row.Sn], row.GetMessageEnvelope().GetMessageId())
	}
}

func TestThreadIndex(t *testing.T) {
	s := openStore(t)
	ctx := t.Context()
	conv := time.Now().UnixNano()
	user := int32(42)
	for _, c := range []int64{conv, conv + 1} {
		for _, edge := range [][2]int64{{101, 0}, {102, 101}, {103, 0}, {104, 102}, {105, 101}} {
			m := envelope(c, edge[0], "message")
			if edge[1] != 0 {
				m.ThreadRootId = proto.Int64(101)
				m.ReplyTo = &sharedv1.ReplyContext{MessageId: edge[1]}
			}
			require.NoError(t, s.Messages.UpsertMessage(ctx, m))
			require.NoError(t, s.Messages.UpsertMessage(ctx, m))
		}
	}
	w := storage.Window{ThreadRootID: 101, Through: math.MaxInt64, Limit: 2}
	check := func(ids ...int64) {
		t.Helper()
		start := time.Now()
		page, err := s.Messages.History(ctx, user, conv, w)
		t.Logf("thread query returned %d rows in %s", len(page), time.Since(start))
		require.NoError(t, err)
		require.Len(t, page, len(ids))
		for i, m := range page {
			require.Equal(t, conv, m.ConversationId)
			require.Equal(t, ids[i], m.MessageId)
			require.Equal(t, int64(101), m.GetThreadRootId())
		}
	}
	check(105, 104)
	w.Through = 103
	check(102)
	w.Forward, w.After, w.Through = true, 102, math.MaxInt64
	check(104, 105)
	m, err := s.Messages.GetMessage(ctx, conv, 104)
	require.NoError(t, err)
	require.Equal(t, int64(102), m.GetReplyTo().GetMessageId())
	m.Edited = true
	m.Body.GetText().Text = "updated"
	require.NoError(t, s.Messages.UpsertMessage(ctx, m))
	m.ThreadRootId = proto.Int64(102)
	require.Error(t, s.Messages.UpsertMessage(ctx, m))
	_, err = s.Messages.DeleteUserMessages(ctx, user, conv, []int64{102, 104})
	require.NoError(t, err)
	w.After = 0
	check(105)
	user++
	check(102, 104)
	w.ThreadRootID = 103
	check()
}

func TestScyllaThreadBackfill(t *testing.T) {
	var cfg config.SyncConfig
	ctx := t.Context()
	require.NoError(t, kxconfig.Load(ctx, &cfg, kxconfig.NewFileSource(os.Getenv("KERYNEX_STORAGE_TEST_CONFIG"))))
	if cfg.Storage.Message != config.Scylla {
		return
	}
	db, err := infra.NewScylla(cfg.Scylla)
	require.NoError(t, err)
	defer db.Close()
	conv := time.Now().UnixNano()
	for _, c := range []int64{conv, conv + 1} {
		for _, id := range []int64{1, 2, 3} {
			parent := id - 1
			if c != conv && id == 2 {
				parent = 0
			}
			require.NoError(t, db.Query("INSERT INTO messages(conversation_id,message_id,reply_to_message_id) VALUES (?,?,?)", c, id, parent).WithContext(ctx).Exec())
		}
	}
	n, err := storage.BackfillThreadRoots(ctx, db)
	require.NoError(t, err)
	require.Equal(t, int64(3), n)
	n, err = storage.BackfillThreadRoots(ctx, db)
	require.NoError(t, err)
	require.Zero(t, n)
	for i := int64(0); i < 2; i++ {
		var id int64
		require.NoError(t, db.Query("SELECT message_id FROM messages_by_thread WHERE conversation_id=? AND thread_root_id=? AND message_id=?", conv+i, i+1, 3).WithContext(ctx).Scan(&id))
		require.Equal(t, int64(3), id)
	}
}

func TestThreadWidePage(t *testing.T) {
	s := openStore(t)
	conv := time.Now().UnixNano()
	ctx := t.Context()
	root := envelope(conv, 100, "root")
	require.NoError(t, s.Messages.UpsertMessage(ctx, root))
	for id := int64(101); id <= 301; id++ {
		m := envelope(conv, id, "reply")
		m.ThreadRootId = proto.Int64(100)
		m.ReplyTo = &sharedv1.ReplyContext{MessageId: 100}
		require.NoError(t, s.Messages.UpsertMessage(ctx, m))
	}
	page, err := s.Messages.History(ctx, 42, conv, storage.Window{After: 100, Through: 301, Limit: 201, ThreadRootID: 100, Forward: true})
	require.NoError(t, err)
	require.Len(t, page, 201)
	for i, m := range page {
		require.Equal(t, 101+int64(i), m.MessageId)
	}
}
