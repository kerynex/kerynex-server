package auth

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	"github.com/kerynex/kerynex-server/internal/domain/user"
	"github.com/kerynex/kerynex-server/internal/middleware"
	"github.com/kerynex/kerynex-server/internal/model"
	"github.com/kerynex/kerynex-server/internal/session"
	"github.com/stretchr/testify/require"
)

func loginFixture(t *testing.T) (*user.PGDeviceRepo, middleware.Identity, session.Store) {
	t.Helper()
	pg := budgetPool(t)
	db := user.NewPGDeviceRepo(pg)
	id := middleware.Identity{}
	err := pg.QueryRow(t.Context(), `INSERT INTO users (username,account_type,created_at,updated_at) VALUES ('login_test',1,1,1) RETURNING id`).Scan(&id.UserID)
	require.NoError(t, err)
	actor := loginRow(id.UserID, "actor")
	_, err = db.EvictAndUpsertTx(t.Context(), actor, "")
	require.NoError(t, err)
	id.DeviceID, id.SessionID = actor.DeviceID, actor.SessionID
	return db, id, session.Store{Redis: budgetCache(t), DB: pg}
}

func loginRow(uid int32, device string) *model.DeviceSession {
	return &model.DeviceSession{UserID: uid, DeviceID: device, LoginAt: 100, SessionID: uuid.NewString(), RefreshTokenHash: uuid.NewString(), AccessTokenHash: uuid.NewString()}
}

func TestLoginBoundaries(t *testing.T) {
	ctx := t.Context()
	db, id, store := loginFixture(t)
	old := loginRow(id.UserID, "target")
	_, err := db.EvictAndUpsertTx(ctx, old, "")
	require.NoError(t, err)
	revoke := user.SessionChange{Kind: user.RevokeOne, DeviceID: old.DeviceID, SessionID: old.SessionID}
	cache := NewSessionStore(store.Redis, store.DB)
	require.NoError(t, cache.CreateSession(ctx, old.AccessTokenHash, sessionData{UserID: id.UserID, DeviceID: old.DeviceID, SessionID: old.SessionID}, time.Minute))
	_, err = store.Lookup(ctx, old.AccessTokenHash)
	require.NoError(t, err)
	next := loginRow(id.UserID, old.DeviceID)
	replaced, err := db.EvictAndUpsertTx(ctx, next, "")
	require.NoError(t, err)
	require.Len(t, replaced, 1)
	require.Equal(t, old.SessionID, replaced[0].SessionID)
	// Simulate delayed cache cleanup and an old confirmation in the same millisecond.
	_, err = store.Lookup(ctx, old.AccessTokenHash)
	require.ErrorIs(t, err, kxerr.ErrInvalidToken)
	require.NoError(t, cache.DeleteSession(ctx, old.AccessTokenHash))
	_, err = db.ApplySessionChange(ctx, id, revoke)
	require.ErrorIs(t, err, kxerr.ErrDeviceNotFound)
	stale := id
	stale.SessionID = uuid.NewString()
	for _, kind := range []user.ChangeKind{user.RevokeOne, user.RevokeAll, user.SetPassword, user.ChangePassword} {
		_, err = db.ApplySessionChange(ctx, stale, user.SessionChange{Kind: kind, DeviceID: next.DeviceID, SessionID: next.SessionID, PasswordHash: "updated"})
		require.ErrorIs(t, err, kxerr.ErrInvalidToken)
	}
	_, err = db.ApplySessionChange(ctx, id, user.SessionChange{Kind: user.SetPassword, PasswordHash: "initial"})
	require.NoError(t, err)
	_, err = db.ApplySessionChange(ctx, id, user.SessionChange{Kind: user.ChangePassword, PreviousHash: "initial", PasswordHash: "updated"})
	require.NoError(t, err)
	_, err = db.EvictAndUpsertTx(ctx, next, "initial")
	require.ErrorIs(t, err, kxerr.ErrInvalidPassword)
	devices, err := db.ListByUser(ctx, id.UserID)
	require.NoError(t, err)
	require.Len(t, devices, 1)
	require.Equal(t, id.SessionID, devices[0].SessionID)
	_, err = db.ApplySessionChange(ctx, middleware.Identity{UserID: id.UserID}, user.SessionChange{Kind: user.ResetPassword, PasswordHash: "reset"})
	require.NoError(t, err)
	devices, err = db.ListByUser(ctx, id.UserID)
	require.NoError(t, err)
	require.Empty(t, devices)
}

func TestConcurrentLoginRefreshRemoval(t *testing.T) {
	ctx := t.Context()
	db, id, _ := loginFixture(t)
	for range 40 {
		old, next := loginRow(id.UserID, "target"), loginRow(id.UserID, "target")
		_, err := db.EvictAndUpsertTx(ctx, old, "")
		require.NoError(t, err)
		var wg sync.WaitGroup
		var rotated, removed, relogged error
		start := make(chan struct{})
		wg.Go(func() {
			<-start
			_, rotated = db.RotateTokens(ctx, id.UserID, old.DeviceID, old.RefreshTokenHash, uuid.NewString(), uuid.NewString())
		})
		wg.Go(func() {
			<-start
			_, removed = db.ApplySessionChange(ctx, id, user.SessionChange{Kind: user.RevokeOne, DeviceID: old.DeviceID, SessionID: old.SessionID})
		})
		wg.Go(func() { <-start; _, relogged = db.EvictAndUpsertTx(ctx, next, "") })
		close(start)
		wg.Wait()
		require.NoError(t, rotated)
		require.NoError(t, relogged)
		if !errors.Is(removed, kxerr.ErrDeviceNotFound) {
			require.NoError(t, removed)
		}
		current, err := db.FindByUserAndDevice(ctx, id.UserID, next.DeviceID)
		require.NoError(t, err)
		require.NotNil(t, current)
		require.Equal(t, next.SessionID, current.SessionID)
		require.True(t, next.RefreshTokenHash == current.RefreshTokenHash && next.AccessTokenHash == current.AccessTokenHash)
	}
}
