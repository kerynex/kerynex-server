package message

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/model"
	"github.com/kerynex/kerynex-server/internal/session"
	"github.com/kerynex/kerynex-server/internal/storage"
	"github.com/redis/go-redis/v9"
)

// Repository provides message data access.
type Repository struct {
	storage.Messages
	rdb redis.UniversalClient
	pg  *pgxpool.Pool
}

// NewRepository creates a new message repository.
func NewRepository(messages storage.Messages, rdb redis.UniversalClient, pg *pgxpool.Pool) *Repository {
	return &Repository{Messages: messages, rdb: rdb, pg: pg}
}

// AllocateMessageID reserves a durable ID before publishing. An abandoned
// reservation may leave a gap, but another writer must never reuse an ID.
func (r *Repository) AllocateMessageID(ctx context.Context, conversationID int64) (int64, error) {
	return r.allocateID(ctx, r.pg, conversationID)
}

func (r *Repository) allocateID(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, conversationID int64) (int64, error) {
	var id int64
	err := db.QueryRow(ctx, `UPDATE message_sequences SET last_id=last_id+1
        WHERE conversation_id=$1 RETURNING last_id`, conversationID).Scan(&id)
	if !errors.Is(err, pgx.ErrNoRows) {
		return id, err
	}
	// On first use after an upgrade the preview can lag the actual history.
	// User zero has no deletion deltas and sees the physical high-water mark.
	rows, err := r.History(ctx, 0, conversationID, storage.Window{Through: math.MaxInt64, Limit: 1})
	if err != nil {
		return 0, fmt.Errorf("read message history high-water mark: %w", err)
	}
	var persisted int64
	if len(rows) > 0 {
		persisted = rows[0].MessageId
	}
	err = db.QueryRow(ctx, `INSERT INTO message_sequences (conversation_id,last_id)
        VALUES ($1,GREATEST($2::bigint, COALESCE((SELECT last_message_id FROM conversations WHERE id=$1),0))+1)
        ON CONFLICT (conversation_id) DO UPDATE SET last_id=GREATEST(message_sequences.last_id+1, EXCLUDED.last_id)
        RETURNING last_id`, conversationID, persisted).Scan(&id)
	return id, err
}

// CanSend checks if a user has permission to send messages in a conversation.
// For PRIVATE: requires contact relationship AND no bidirectional block.
// For GROUP: requires active group membership.
func (r *Repository) CanSend(ctx context.Context, conversationID int64, userID int32) (bool, error) {
	peerA, peerB := model.ConversationUserIDs(conversationID)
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
		var dummy int
		err := r.pg.QueryRow(ctx, `
			SELECT 1 FROM contacts WHERE user_id = $1 AND contact_user_id = $2
			  AND NOT EXISTS (
			    SELECT 1 FROM blocked_users
			    WHERE (user_id = $1 AND blocked_user_id = $2)
			       OR (user_id = $2 AND blocked_user_id = $1)
			  )`,
			userID, peerID,
		).Scan(&dummy)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	}
	return storage.ActiveGroupMember(ctx, r.pg, conversationID, userID)
}

// CanRead preserves private chat history after contact changes. Group history
// always requires membership, regardless of cached conversation preferences.
func (r *Repository) CanRead(ctx context.Context, conversationID int64, userID int32) (bool, error) {
	if model.ConversationType(conversationID) == sharedv1.ConversationType_CONVERSATION_TYPE_GROUP {
		return storage.ActiveGroupMember(ctx, r.pg, conversationID, userID)
	}
	// Fast path: user_conversations record exists (most common case).
	var dummy int
	err := r.pg.QueryRow(ctx,
		`SELECT 1 FROM user_conversations WHERE conversation_id = $1 AND user_id = $2`,
		conversationID, userID,
	).Scan(&dummy)
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}

	peerA, peerB := model.ConversationUserIDs(conversationID)
	var peerID int32
	switch userID {
	case peerA:
		peerID = peerB
	case peerB:
		peerID = peerA
	default:
		return false, nil
	}
	err = r.pg.QueryRow(ctx, `SELECT 1 FROM contacts WHERE user_id=$1 AND contact_user_id=$2`, userID, peerID).Scan(&dummy)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// visibleMessage applies both kinds of personal deletion to point reads.
func (r *Repository) visibleMessage(ctx context.Context, userID int32, conv, id int64) (*sharedv1.MessageEnvelope, error) {
	if id <= 0 {
		return nil, nil
	}
	var watermark int64
	err := r.pg.QueryRow(ctx, `SELECT COALESCE(MAX(max_deleted_message_id),0) FROM user_conversations WHERE user_id=$1 AND conversation_id=$2`, userID, conv).Scan(&watermark)
	if err != nil {
		return nil, fmt.Errorf("read deletion watermark: %w", err)
	}
	if id <= watermark {
		return nil, nil
	}
	rows, err := r.authorizedHistory(ctx, userID, conv, storage.Window{After: id - 1, Through: id, Limit: 1})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

// GetMessageHistory applies the user's deletion watermark before paging.
// A missing membership row is normal before the first delivery.
func (r *Repository) GetMessageHistory(ctx context.Context, userID int32, conversationID int64, beforeID, afterID *int64, limit int) ([]*sharedv1.MessageEnvelope, error) {
	return r.history(ctx, userID, conversationID, 0, beforeID, afterID, limit)
}

func (r *Repository) history(ctx context.Context, userID int32, conversationID, root int64, beforeID, afterID *int64, limit int) ([]*sharedv1.MessageEnvelope, error) {
	if limit <= 0 {
		limit = 50
	}
	w := storage.Window{Through: math.MaxInt64, Limit: limit + 1, ThreadRootID: root}
	err := r.pg.QueryRow(ctx,
		`SELECT COALESCE(max_deleted_message_id,0) FROM user_conversations WHERE conversation_id=$1 AND user_id=$2`, conversationID, userID).Scan(&w.After)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("read deletion watermark: %w", err)
	}
	if root > 0 {
		w.After = max(w.After, root)
	}
	if afterID != nil {
		w.After = max(w.After, *afterID)
		w.Forward = true
	} else if beforeID != nil {
		if *beforeID <= w.After {
			return nil, nil
		}
		w.Through = *beforeID - 1
	}
	return r.authorizedHistory(ctx, userID, conversationID, w)
}

// DeleteUserHistory updates max_deleted_message_id in PostgreSQL.
func (r *Repository) DeleteUserHistory(ctx context.Context, userID int32, conversationID, upToMessageID int64) error {
	q := `UPDATE user_conversations SET max_deleted_message_id = GREATEST(max_deleted_message_id, $3)
		WHERE conversation_id = $1 AND user_id = $2`
	_, err := r.pg.Exec(ctx, q, conversationID, userID, upToMessageID)
	return err
}

// ListConversationMemberIDs returns all member user IDs for a conversation.
func (r *Repository) ListConversationMemberIDs(ctx context.Context, conversationID int64) ([]int32, error) {
	return storage.ConversationRecipients(ctx, r.pg, conversationID)
}

// ListOnlineDevices returns device IDs for a user that have active
// connections registered in Redis (conn:{user_id}:{session_id}:{device_id}).
// Queries device_sessions from PG first, then checks online status
// via pipelined EXISTS — avoids SCAN which is O(N) on the keyspace.
func (r *Repository) ListOnlineDevices(ctx context.Context, userID int32) ([]string, error) {
	rows, err := r.pg.Query(ctx, `SELECT device_id,session_id FROM device_sessions WHERE user_id = $1`, userID)
	if err != nil {
		return nil, fmt.Errorf("list devices: %w", err)
	}
	defer rows.Close()

	var allDevices, keys []string
	for rows.Next() {
		var deviceID, sid string
		if err := rows.Scan(&deviceID, &sid); err != nil {
			return nil, fmt.Errorf("scan device_id: %w", err)
		}
		allDevices = append(allDevices, deviceID)
		keys = append(keys, session.OnlineKey(userID, deviceID, sid))
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate devices: %w", err)
	}
	if len(allDevices) == 0 {
		return nil, nil
	}

	pipe := r.rdb.Pipeline()
	cmds := make([]*redis.IntCmd, len(allDevices))
	for i, key := range keys {
		cmds[i] = pipe.Exists(ctx, key)
	}
	_, _ = pipe.Exec(ctx)

	var online []string
	for i, cmd := range cmds {
		if cmd.Err() == nil && cmd.Val() > 0 {
			online = append(online, allDevices[i])
		}
	}
	return online, nil
}
