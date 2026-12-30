package storage

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/model"
)

// ConversationRecipients resolves both stored and streaming message recipients.
// Per-user conversation settings may outlive group membership.
func ConversationRecipients(ctx context.Context, pool *pgxpool.Pool, id int64) ([]int32, error) {
	q := "SELECT user_id FROM user_conversations WHERE conversation_id = $1"
	args := []any{id}
	if model.ConversationType(id) == sharedv1.ConversationType_CONVERSATION_TYPE_GROUP {
		q = `SELECT gm.user_id FROM group_members gm JOIN groups g ON g.id = gm.group_id
     WHERE gm.group_id = $1::bigint AND g.status = $2`
		args = append(args, int16(sharedv1.GroupStatus_GROUP_STATUS_NORMAL))
	}
	rows, err := pool.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("query conversation recipients: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[int32])
}

// ActiveGroupMember checks the full conversation ID without narrowing it.
func ActiveGroupMember(ctx context.Context, pool *pgxpool.Pool, id int64, userID int32) (bool, error) {
	var active bool
	err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM group_members gm
 JOIN groups g ON gm.group_id=g.id WHERE gm.group_id=$1::bigint AND gm.user_id=$2 AND g.status=$3)`,
		id, userID, int16(sharedv1.GroupStatus_GROUP_STATUS_NORMAL)).Scan(&active)
	return active, err
}
