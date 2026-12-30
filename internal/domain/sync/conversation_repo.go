package sync

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kerynex/kerynex-server/internal/storage"
)

// ConversationRepo manages conversation metadata in PostgreSQL.
type ConversationRepo struct {
	pool *pgxpool.Pool
}

// NewConversationRepo creates a new PostgreSQL conversation repository.
func NewConversationRepo(pool *pgxpool.Pool) *ConversationRepo {
	return &ConversationRepo{pool: pool}
}

// ConversationMember represents a member of a conversation.
type ConversationMember struct {
	UserID    int32
	IsMuted   bool
	IsDeleted bool
}

// UpsertConversation creates or updates conversation metadata when a
// new message arrives. Uses INSERT ON CONFLICT to handle both new
// conversations (created by first message) and existing ones.
func (r *ConversationRepo) UpsertConversation(ctx context.Context, conversationID int64, convType int16, messageID int64, messageTime int64) error {
	q := `INSERT INTO conversations (id, type, last_message_id, last_message_time, created_at)
		VALUES ($1, $2, $3, $4, $4)
		ON CONFLICT (id) DO UPDATE SET
			last_message_id = GREATEST(conversations.last_message_id, EXCLUDED.last_message_id),
			last_message_time = GREATEST(conversations.last_message_time, EXCLUDED.last_message_time)`
	_, err := r.pool.Exec(ctx, q, conversationID, convType, messageID, messageTime)
	return err
}

// RestoreDeletedMembers clears is_deleted for all soft-deleted members
// of a conversation when a new message arrives.
func (r *ConversationRepo) RestoreDeletedMembers(ctx context.Context, conversationID int64) error {
	q := `UPDATE user_conversations SET is_deleted = false
		WHERE conversation_id = $1 AND is_deleted = true
        AND ((conversation_id >> 32) <> 0 OR EXISTS (
            SELECT 1 FROM group_members gm WHERE gm.group_id = user_conversations.conversation_id
            AND gm.user_id = user_conversations.user_id))`
	_, err := r.pool.Exec(ctx, q, conversationID)
	return err
}

// EnsureMember creates a conversation member record if it doesn't exist.
// Used when a conversation is created by first message delivery.
func (r *ConversationRepo) EnsureMember(ctx context.Context, conversationID int64, userID int32) error {
	q := `INSERT INTO user_conversations (conversation_id, user_id)
		VALUES ($1, $2) ON CONFLICT DO NOTHING`
	_, err := r.pool.Exec(ctx, q, conversationID, userID)
	return err
}

// EnsureGroupMembers syncs group_members into user_conversations for a
// GROUP conversation. Called on first message to ensure all group members
// appear in user_conversations.
func (r *ConversationRepo) EnsureGroupMembers(ctx context.Context, conversationID int64, groupID int32) error {
	q := `INSERT INTO user_conversations (conversation_id, user_id)
		SELECT $1, user_id FROM group_members WHERE group_id = $2
		ON CONFLICT DO NOTHING`
	_, err := r.pool.Exec(ctx, q, conversationID, groupID)
	return err
}

// ListMemberIDs returns all member user IDs for a conversation.
func (r *ConversationRepo) ListMemberIDs(ctx context.Context, conversationID int64) ([]int32, error) {
	return storage.ConversationRecipients(ctx, r.pool, conversationID)
}

// UpdateSenderLastRead advances the sender's last_read_message_id to
// the message they just sent. A user implicitly "reads" their own
// messages, so no explicit MarkAsRead is needed from the client.
func (r *ConversationRepo) UpdateSenderLastRead(ctx context.Context, conversationID int64, userID int32, messageID int64) error {
	q := `UPDATE user_conversations SET last_read_message_id = GREATEST(last_read_message_id, $3)
		WHERE conversation_id = $1 AND user_id = $2`
	_, err := r.pool.Exec(ctx, q, conversationID, userID, messageID)
	return err
}
