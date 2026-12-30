package model

import sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"

// Conversation represents a row in the conversations table.
type Conversation struct {
	ID              int64 `db:"id"`
	Type            int16 `db:"type"`
	LastMessageID   int64 `db:"last_message_id"`
	LastMessageTime int64 `db:"last_message_time"`
	CreatedAt       int64 `db:"created_at"`
}

// UserConversation represents a row in the user_conversations table.
type UserConversation struct {
	ConversationID      int64 `db:"conversation_id"`
	UserID              int32 `db:"user_id"`
	LastReadMessageID   int64 `db:"last_read_message_id"`
	IsMuted             bool  `db:"is_muted"`
	IsDeleted           bool  `db:"is_deleted"`
	MaxDeletedMessageID int64 `db:"max_deleted_message_id"`
}

// UserConversationView is the joined view of a conversation from a
// specific user's perspective (conversations JOIN user_conversations).
type UserConversationView struct {
	ID                int64
	Type              int16
	LastMessageID     int64
	LastMessageTime   int64
	LastReadMessageID int64
	IsMuted           bool
	PeerID            int32
}

// ToProto converts a UserConversationView to a ConversationInfo proto.
func (v *UserConversationView) ToProto() *sharedv1.ConversationInfo {
	return &sharedv1.ConversationInfo{
		ConversationId:    v.ID,
		Type:              sharedv1.ConversationType(v.Type),
		IsMuted:           v.IsMuted,
		LastMessageTime:   v.LastMessageTime,
		LastMessageId:     v.LastMessageID,
		LastReadMessageId: v.LastReadMessageID,
		PeerId:            v.PeerID,
	}
}
