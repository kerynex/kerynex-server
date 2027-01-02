package message

import (
	"testing"

	kxerr "github.com/kerynex/kerynex-proto/errors"
	"github.com/kerynex/kerynex-server/internal/domain/group"
	"github.com/stretchr/testify/require"
)

// Exercise membership and invitation constraints with the migrated chat schema.
func TestInviteLifecycle(t *testing.T) {
	s, ctx := privacyFixture(t)
	setupReactionGroup(t, ctx, s)
	repo := group.NewPGRepo(s.repo.pg)
	_, err := s.repo.pg.Exec(ctx, `
 UPDATE group_members SET role=1 WHERE user_id=1;
 INSERT INTO users(id,username,account_type,created_at,updated_at)
 VALUES(3,'user3',1,1,1),(4,'user4',1,1,1)`)
	require.NoError(t, err)
	require.NoError(t, repo.SetAdmin(ctx, 123, 1, 2, true))
	issue := func(d string) {
		expires, err := repo.IssueInvite(ctx, 123, 2, []byte(d))
		require.NoError(t, err)
		require.Positive(t, expires)
	}
	denied := func(d string) {
		_, _, err := repo.Redeem(ctx, 3, []byte(d), 10)
		require.ErrorIs(t, err, kxerr.ErrGroupNotFound)
	}
	issue("one")
	issue("two")
	denied("one")
	_, err = s.repo.pg.Exec(ctx, "UPDATE group_invites SET expires_at=now() - interval '1 minute'")
	require.NoError(t, err)
	denied("two")
	issue("three")
	require.NoError(t, repo.SetAdmin(ctx, 123, 1, 2, false))
	require.NoError(t, repo.SetAdmin(ctx, 123, 1, 2, true))
	denied("three")
	issue("four")
	results := make(chan error, 2)
	for _, uid := range []int32{3, 4} {
		go func() {
			_, _, err := repo.Redeem(ctx, uid, []byte("four"), 3)
			results <- err
		}()
	}
	a, b := <-results, <-results
	if a != nil {
		a, b = b, a
	}
	require.NoError(t, a)
	require.ErrorIs(t, b, kxerr.ErrGroupMemberLimit)
	_, err = s.repo.pg.Exec(ctx, "DELETE FROM group_members WHERE user_id=2")
	require.NoError(t, err)
	denied("four")
}
