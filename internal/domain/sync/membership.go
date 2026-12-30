package sync

import (
	"context"
	"fmt"
	"math"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
)

// Private conversation IDs have nonzero high bits. Do not treat removal
// notifications as protected payloads: they must reach the departed account.
func payloadGroup(update *sharedv1.SnUpdate) int64 {
	id := update.GetMessageEnvelope().GetConversationId()
	if id == 0 {
		id = update.GetMessageReactionsChanged().GetState().GetConversationId()
	}
	if id>>32 != 0 {
		return 0
	}
	return id
}

// Recheck previously persisted updates against current membership in one batch.
// Keep each sequence number intact so a revoked payload cannot create a sync gap.
func filterGroupReplay(ctx context.Context, pool *pgxpool.Pool, userID int32, updates []*sharedv1.SnUpdate) error {
	ids := make([]int64, 0)
	for _, u := range updates {
		if group := payloadGroup(u); group > 0 {
			ids = append(ids, group)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	if pool == nil {
		return fmt.Errorf("missing membership store")
	}
	rows, err := pool.Query(ctx, `SELECT gm.group_id FROM group_members gm JOIN groups g ON gm.group_id=g.id
  WHERE gm.user_id=$1 AND gm.group_id=ANY($2::bigint[]) AND g.status=$3`, userID, ids, int16(sharedv1.GroupStatus_GROUP_STATUS_NORMAL))
	if err != nil {
		return fmt.Errorf("check replay membership: %w", err)
	}
	active, err := pgx.CollectRows(rows, pgx.RowTo[int32])
	if err != nil {
		return fmt.Errorf("read replay membership: %w", err)
	}
	allowed := make(map[int64]bool, len(active))
	for _, group := range active {
		allowed[int64(group)] = true
	}
	for i, u := range updates {
		group := payloadGroup(u)
		if group == 0 || allowed[group] {
			continue
		}
		if group < 1 || group > math.MaxInt32 {
			return fmt.Errorf("invalid group identifier in update")
		}
		updates[i] = &sharedv1.SnUpdate{Sn: u.Sn, Update: &sharedv1.SnUpdate_RemovedFromGroup{
			RemovedFromGroup: &sharedv1.RemovedFromGroupEvent{GroupId: int32(group)},
		}}
	}
	return nil
}
