package sync

import (
	"context"
	"testing"

	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/storage"
	"github.com/stretchr/testify/require"
)

type threadUpdates struct{ storage.Updates }

func (threadUpdates) GetCurrentSN(context.Context, int32) (int32, error) { return 7, nil }
func (threadUpdates) GetDifference(context.Context, int32, int32, int) ([]*sharedv1.SnUpdate, error) {
	msg := &sharedv1.MessageEnvelope{ConversationId: 1 << 33, MessageId: 3, ReplyTo: &sharedv1.ReplyContext{MessageId: 2}}
	return []*sharedv1.SnUpdate{{Sn: 7, Update: &sharedv1.SnUpdate_MessageEnvelope{MessageEnvelope: msg}}}, nil
}

func TestIncompleteThreadNeedsCanonicalHistory(t *testing.T) {
	updates, sn, more, reset, err := NewSyncService(threadUpdates{}, nil, 100, 50).GetDifference(t.Context(), 1, 6)
	require.NoError(t, err)
	require.Empty(t, updates)
	require.Equal(t, int32(7), sn)
	require.False(t, more)
	require.True(t, reset)
}
