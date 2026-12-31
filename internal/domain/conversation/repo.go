package conversation

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/model"
	"github.com/kerynex/kerynex-server/internal/storage"
)

// Repository defines conversation data access.
type Repository interface {
	FindByID(ctx context.Context, conversationID int64, userID int32) (*model.UserConversationView, error)
	ListByUser(ctx context.Context, userID int32, beforeTime *int64, limit int) ([]*model.UserConversationView, error)
	UpdateAction(ctx context.Context, conversationID int64, userID int32, isMuted *bool, isDeleted *bool, maxDeletedMsgID *int64) error
	UpdateLastRead(ctx context.Context, conversationID int64, userID int32, upToMessageID int64) (position int64, found bool, err error)
	// CheckAccess verifies the user has a valid relationship for this conversation
	// (contact for PRIVATE, group member for GROUP), independent of user_conversations existence.
	CheckAccess(ctx context.Context, conversationID int64, userID int32) (bool, error)
	// EnsureMember creates a user_conversations record if it doesn't exist (upsert).
	EnsureMember(ctx context.Context, conversationID int64, userID int32) error
}

// PGRepo implements Repository using PostgreSQL.
type PGRepo struct {
	pool *pgxpool.Pool
}

var _ Repository = (*PGRepo)(nil)

// NewPGRepo creates a new PostgreSQL conversation repository.
func NewPGRepo(pool *pgxpool.Pool) *PGRepo {
	return &PGRepo{pool: pool}
}

// A stale settings row must not expose new group activity or restore access.
const visibleConversation = `cm.is_deleted = false AND ((c.id >> 32) <> 0 OR EXISTS (
 SELECT 1 FROM group_members gm JOIN groups g ON g.id = gm.group_id
 WHERE gm.group_id = c.id AND gm.user_id = cm.user_id AND g.status = 1))`

const convColumns = `c.id, c.type, c.last_message_id, c.last_message_time,
	cm.last_read_message_id, cm.is_muted`

func (r *PGRepo) FindByID(ctx context.Context, conversationID int64, userID int32) (*model.UserConversationView, error) {
	q := fmt.Sprintf(`SELECT %s FROM conversations c
		JOIN user_conversations cm ON cm.conversation_id = c.id AND cm.user_id = $2
		WHERE c.id = $1 AND %s`, convColumns, visibleConversation)
	row := r.pool.QueryRow(ctx, q, conversationID, userID)
	return scanView(row, userID)
}

func (r *PGRepo) ListByUser(ctx context.Context, userID int32, beforeTime *int64, limit int) ([]*model.UserConversationView, error) {
	if limit <= 0 {
		limit = 20
	}
	q := fmt.Sprintf(`SELECT %s FROM conversations c
		JOIN user_conversations cm ON cm.conversation_id = c.id AND cm.user_id = $1
		WHERE %s`, convColumns, visibleConversation)
	args := []any{userID}

	if beforeTime != nil {
		q += ` AND c.last_message_time < $2 ORDER BY c.last_message_time DESC LIMIT $3`
		args = append(args, *beforeTime, limit+1)
	} else {
		q += ` ORDER BY c.last_message_time DESC LIMIT $2`
		args = append(args, limit+1)
	}

	rows, err := r.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list conversations: %w", err)
	}
	defer rows.Close()

	var views []*model.UserConversationView
	for rows.Next() {
		v, err := scanViewFromRows(rows, userID)
		if err != nil {
			return nil, err
		}
		views = append(views, v)
	}
	return views, rows.Err()
}

func (r *PGRepo) UpdateAction(ctx context.Context, conversationID int64, userID int32, isMuted *bool, isDeleted *bool, maxDeletedMsgID *int64) error {
	q := `UPDATE user_conversations SET `
	var args []any
	idx := 1
	var setClauses []string

	if isMuted != nil {
		setClauses = append(setClauses, fmt.Sprintf("is_muted = $%d", idx))
		args = append(args, *isMuted)
		idx++
	}
	if isDeleted != nil {
		setClauses = append(setClauses, fmt.Sprintf("is_deleted = $%d", idx))
		args = append(args, *isDeleted)
		idx++
	}
	if maxDeletedMsgID != nil {
		setClauses = append(setClauses, fmt.Sprintf("max_deleted_message_id = GREATEST(max_deleted_message_id, $%d)", idx))
		args = append(args, *maxDeletedMsgID)
		idx++
	}

	if len(setClauses) == 0 {
		return nil
	}

	for i, clause := range setClauses {
		if i > 0 {
			q += ", "
		}
		q += clause
	}
	q += fmt.Sprintf(" WHERE conversation_id = $%d AND user_id = $%d", idx, idx+1)
	args = append(args, conversationID, userID)

	_, err := r.pool.Exec(ctx, q, args...)
	return err
}

func (r *PGRepo) UpdateLastRead(ctx context.Context, conversationID int64, userID int32, upToMessageID int64) (int64, bool, error) {
	// An old device must never publish an earlier receipt, and a future
	// position must not mark messages that have not arrived yet.
	q := `UPDATE user_conversations cm SET last_read_message_id =
        GREATEST(cm.last_read_message_id,LEAST(c.last_message_id,$3))
        FROM conversations c WHERE cm.conversation_id=$1 AND cm.user_id=$2
        AND c.id=cm.conversation_id AND ` + visibleConversation + `
        RETURNING cm.last_read_message_id`
	var position int64
	err := r.pool.QueryRow(ctx, q, conversationID, userID, upToMessageID).Scan(&position)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	return position, err == nil, err
}

// CheckAccess verifies the user has a valid relationship for this conversation,
// independent of whether a user_conversations record exists.
// PRIVATE: requires contact relationship (either direction).
// GROUP: requires active group membership.
func (r *PGRepo) CheckAccess(ctx context.Context, conversationID int64, userID int32) (bool, error) {
	peerA, peerB := model.ConversationUserIDs(conversationID)
	var dummy int
	var err error
	if peerA != 0 {
		// PRIVATE
		var peerID int32
		switch userID {
		case peerA:
			peerID = peerB
		case peerB:
			peerID = peerA
		default:
			return false, nil
		}
		err = r.pool.QueryRow(ctx,
			`SELECT 1 FROM contacts WHERE user_id = $1 AND contact_user_id = $2`,
			userID, peerID,
		).Scan(&dummy)
	} else {
		return storage.ActiveGroupMember(ctx, r.pool, conversationID, userID)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// EnsureMember creates a user_conversations record if it doesn't exist (upsert).
// Also ensures the conversations record exists (required by foreign key).
func (r *PGRepo) EnsureMember(ctx context.Context, conversationID int64, userID int32) error {
	convType := model.ConversationType(conversationID)
	// Ensure conversations record exists first (FK constraint).
	q1 := `INSERT INTO conversations (id, type, last_message_id, last_message_time, created_at)
		VALUES ($1, $2, 0, 0, $3) ON CONFLICT DO NOTHING`
	now := time.Now().UnixMilli()
	if _, err := r.pool.Exec(ctx, q1, conversationID, int16(convType), now); err != nil { //nolint:gosec
		return err
	}
	q2 := `INSERT INTO user_conversations (conversation_id, user_id)
		VALUES ($1, $2) ON CONFLICT DO NOTHING`
	_, err := r.pool.Exec(ctx, q2, conversationID, userID)
	return err
}

func scanView(row pgx.Row, userID int32) (*model.UserConversationView, error) {
	v := &model.UserConversationView{}
	err := row.Scan(&v.ID, &v.Type, &v.LastMessageID, &v.LastMessageTime, &v.LastReadMessageID, &v.IsMuted)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	v.PeerID = model.ConversationPeerID(v.ID, sharedv1.ConversationType(v.Type), userID)
	return v, nil
}

func scanViewFromRows(rows pgx.Rows, userID int32) (*model.UserConversationView, error) {
	v := &model.UserConversationView{}
	err := rows.Scan(&v.ID, &v.Type, &v.LastMessageID, &v.LastMessageTime, &v.LastReadMessageID, &v.IsMuted)
	if err != nil {
		return nil, err
	}
	v.PeerID = model.ConversationPeerID(v.ID, sharedv1.ConversationType(v.Type), userID)
	return v, nil
}
