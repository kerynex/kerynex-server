package auth

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/kerynex/kerynex-server/internal/middleware"
	"github.com/stretchr/testify/require"
)

func TestConcurrentCodeReservationAndConsumption(t *testing.T) {
	store := NewSessionStore(budgetCache(t), budgetPool(t))
	id := uuid.NewString() + "@example.org"
	ctx := middleware.WithClientIP(t.Context(), uuid.NewString())
	code, err := GenerateVerifyCode()
	require.NoError(t, err)
	var wg sync.WaitGroup
	tokens := make(chan string, 16)
	for range 16 {
		wg.Go(func() {
			token, err := store.CreateVerifySession(ctx, code, id, "email")
			if err == nil {
				tokens <- token
			}
		})
	}
	wg.Wait()
	require.Len(t, tokens, 1)
	token := <-tokens
	var wins atomic.Int32
	for range 16 {
		wg.Go(func() {
			_, _, err := store.ValidateVerifyCode(ctx, token, code)
			if err == nil {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	require.Equal(t, int32(1), wins.Load())
	_, err = store.CreateResetVerifySession(ctx, code, id, "email", 1)
	require.Error(t, err)
	id = uuid.NewString() + "@example.org"
	token, err = store.CreateVerifySession(ctx, code, id, "email")
	require.NoError(t, err)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	store.DeleteVerifySession(cancelled, token, id)
	token, err = store.CreateVerifySession(ctx, code, id, "email")
	require.NoError(t, err)
	for range verifyMaxAttempts {
		_, _, err = store.ValidateVerifyCode(ctx, token, "bad")
		require.Error(t, err)
	}
	_, _, err = store.ValidateVerifyCode(ctx, token, code)
	require.Error(t, err)
}
