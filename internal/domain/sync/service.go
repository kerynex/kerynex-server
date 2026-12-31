package sync

import (
	"context"
	"github.com/jackc/pgx/v5/pgxpool"

	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/storage"
)

// SyncService implements the SyncService RPC business logic.
type SyncService struct {
	pool     *pgxpool.Pool
	repo     storage.Updates
	maxGap   int32
	maxBatch int
}

// NewSyncService creates a new sync service.
func NewSyncService(repo storage.Updates, pool *pgxpool.Pool, maxGap int32, maxBatch int) *SyncService {
	return &SyncService{pool: pool, repo: repo, maxGap: maxGap, maxBatch: maxBatch}
}

// GetCurrentState returns the latest sn for a user.
func (s *SyncService) GetCurrentState(ctx context.Context, userID int32) (*sharedv1.UpdateState, error) {
	sn, err := s.repo.GetCurrentSN(ctx, userID)
	if err != nil {
		return nil, err
	}
	return &sharedv1.UpdateState{LatestSn: sn}, nil
}

// GetDifference returns updates after the given sn.
func (s *SyncService) GetDifference(ctx context.Context, userID int32, afterSN int32) ([]*sharedv1.SnUpdate, int32, bool, bool, error) {
	currentSN, err := s.repo.GetCurrentSN(ctx, userID)
	if err != nil {
		return nil, 0, false, false, err
	}

	// If gap is too large, signal full resync.
	if currentSN-afterSN > s.maxGap {
		return nil, currentSN, false, true, nil
	}

	updates, err := s.repo.GetDifference(ctx, userID, afterSN, s.maxBatch)
	if err != nil {
		return nil, 0, false, false, err
	}

	hasMore := len(updates) > s.maxBatch
	if hasMore {
		updates = updates[:s.maxBatch]
	}

	if err := filterGroupReplay(ctx, s.pool, userID, updates); err != nil {
		return nil, 0, false, false, err
	}
	// Scrub replay while background erasure is still catching up.
	if len(updates) > 0 && s.pool != nil {
		ids := make([]int32, 0, len(updates))
		for _, u := range updates {
			if uid := storage.UpdateAuthor(u); uid > 0 {
				ids = append(ids, uid)
			}
			if uid := u.GetMessageEnvelope().GetReplyTo().GetSenderId(); uid > 0 {
				ids = append(ids, uid)
			}
		}
		retired, err := storage.Retired(ctx, s.pool, ids)
		if err != nil {
			return nil, 0, false, false, err
		}
		for _, u := range updates {
			if id := storage.UpdateAuthor(u); retired[id] {
				storage.ScrubUpdate(u, id)
			}
			if id := u.GetMessageEnvelope().GetReplyTo().GetSenderId(); retired[id] {
				storage.ScrubUpdate(u, id)
			}
		}
	}
	// A reply without a root cannot be placed correctly by a reconnecting
	// client. Use the existing full-sync signal to reload canonical history.
	for _, u := range updates {
		m := u.GetMessageEnvelope()
		if m.GetReplyTo() != nil && m.GetThreadRootId() == 0 {
			return nil, currentSN, false, true, nil
		}
	}
	newSN := afterSN
	if len(updates) > 0 {
		newSN = updates[len(updates)-1].Sn
	}

	return updates, newSN, hasMore, false, nil
}
