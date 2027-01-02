package message

import (
	"context"
	"crypto/sha256"
	"os"
	"regexp"
	"strings"
	"testing"

	"connectrpc.com/connect"
	api "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	"github.com/kerynex/kerynex-server/internal/domain/auth"
	"github.com/kerynex/kerynex-server/internal/domain/user"
	"github.com/kerynex/kerynex-server/internal/middleware"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

type deletionInbox struct{ body string }

func (b *deletionInbox) SendEmail(_ context.Context, _, _, body string) error {
	b.body = body
	return nil
}
func (b *deletionInbox) SendSMS(_ context.Context, _, body string) error { b.body = body; return nil }
func (b *deletionInbox) read(t *testing.T) (string, string) {
	t.Helper()
	token := regexp.MustCompile("[a-zA-Z0-9_-]{43}").FindString(b.body)
	code := regexp.MustCompile("[0-9]{6}").FindString(b.body)
	require.True(t, len(token) == 43 && len(code) == 6)
	b.body = ""
	return token, code
}

func TestDeletionReceipt(t *testing.T) {
	addr := os.Getenv("KERYNEX_TEST_REDIS")
	if addr == "" {
		t.Skip("requires isolated Redis")
	}
	s, ctx := privacyFixture(t)
	pg := s.repo.pg
	cache := redis.NewClient(&redis.Options{Addr: addr, DB: 12})
	defer cache.Close()
	store := auth.NewSessionStore(cache, pg)
	store.DevelopmentFixedCode = true
	inbox := new(deletionInbox)
	sender, err := auth.NewCompositeCodeSender(inbox, inbox, auth.CodeSenderConfig{})
	require.NoError(t, err)
	h := Safety{Messages: s, Auth: auth.NewService(user.NewPGRepo(pg), user.NewPGDeviceRepo(pg), store, sender, nil, auth.ServiceConfig{})}
	exec := func(query string) { t.Helper(); _, err := pg.Exec(ctx, query); require.NoError(t, err) }
	exec(`INSERT INTO users(id,username,email,phone,account_type,created_at,updated_at) VALUES
 (1,'web','one@example.org',NULL,1,1,1),(2,'app',NULL,'+14155550123',1,1,1)`)
	check := func(token, want string) {
		t.Helper()
		r, e := h.ReadHelp(ctx, connect.NewRequest(&api.ReadHelpRequest{Receipt: token}))
		if want == "" {
			require.Equal(t, connect.CodeNotFound, connect.CodeOf(e))
			return
		}
		require.NoError(t, e)
		require.Zero(t, r.Msg.CaseId)
		require.Empty(t, r.Msg.Response)
		require.Equal(t, want, r.Msg.Status)
	}
	web := func(email string) string {
		t.Helper()
		challenge, _, e := h.Auth.RequestHelpCode(ctx, email, "delete")
		require.NoError(t, e)
		token, code := inbox.read(t)
		check(token, "")
		require.NoError(t, h.Auth.DeleteByEmail(ctx, challenge, code))
		require.Error(t, h.Auth.DeleteByEmail(ctx, challenge, code))
		return token
	}
	exec(`INSERT INTO follow_ups(user_id,conversation_id,message_id) VALUES (1,3,9),(2,3,9);
 INSERT INTO follow_up_receipts(user_id,request_id,request_hash,version)
 SELECT user_id,gen_random_uuid(),'test',version FROM follow_ups`)
	assertPrivateRows := func(expected int) {
		t.Helper()
		var items, receipts int
		require.NoError(t, pg.QueryRow(ctx, `SELECT (SELECT count(*) FROM follow_ups), (SELECT count(*) FROM follow_up_receipts)`).Scan(&items, &receipts))
		require.Equal(t, expected, items)
		require.Equal(t, expected, receipts)
	}
	token := web("one@example.org")
	assertPrivateRows(1)
	check(strings.Repeat("A", 43), "")
	check(token, "cleanup_messages")
	hash := sha256.Sum256([]byte(token))
	var matched bool
	require.NoError(t, pg.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM deletion_receipts WHERE user_id=1 AND receipt_hash=$1)", hash[:]).Scan(&matched))
	require.True(t, matched)
	exec("UPDATE account_erasure SET stage='updates'")
	check(token, "cleanup_updates")
	exec("UPDATE account_erasure SET stage='files'")
	check(token, "cleanup_files")
	exec("UPDATE deletion_receipts SET issued_at=now()-interval '31 days'")
	check(token, "cleanup_delayed")
	exec("UPDATE account_erasure SET stage='done'")
	check(token, "cleanup_delayed")
	exec("UPDATE account_erasure SET completed_at=now()")
	check(token, "cleanup_complete")
	unknown := web("unknown@example.org")
	check(unknown, "cleanup_complete")

	actor := middleware.Identity{UserID: 2, DeviceID: "test"}
	require.NoError(t, pg.QueryRow(ctx, `INSERT INTO device_sessions(user_id,device_id,device_type,refresh_token_hash,login_at,last_active_at)
 VALUES(2,'test',2,'test',0,0) RETURNING session_id::text`).Scan(&actor.SessionID))
	ticket, _, err := h.Auth.RequestDeletion(ctx, actor)
	require.NoError(t, err)
	phone, code := inbox.read(t)
	check(phone, "")
	require.NoError(t, h.Auth.DeleteAccount(ctx, actor, ticket, code))
	assertPrivateRows(0)
	check(phone, "cleanup_messages")
	exec("UPDATE account_erasure SET completed_at=now()-interval '31 days' WHERE user_id=1")
	exec("UPDATE deletion_receipts SET issued_at=now()-interval '31 days' WHERE user_id IS NULL")
	check(token, "")
	check(unknown, "")
	res, err := pg.Exec(ctx, pruneReceipts)
	require.NoError(t, err)
	require.EqualValues(t, 2, res.RowsAffected())
	check(phone, "cleanup_messages")
}
