package model

import sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"

// MessageStatus represents the status stored in messages.status.
type MessageStatus int8

const (
	MessageStatusNormal   MessageStatus = 0
	MessageStatusRecalled MessageStatus = 1
)

// DeltaOpType represents the operation type stored in user_message_deltas.op_type.
type DeltaOpType int8

const (
	DeltaOpTypeDelete       DeltaOpType = 1
	DeltaOpTypeUpdateStatus DeltaOpType = 2
)

// Message represents a row in the messages table.
type Message struct {
	ConversationID   int64                `db:"conversation_id"`
	MessageID        int64                `db:"message_id"`
	SenderID         int32                `db:"sender_id"`
	MsgType          sharedv1.MessageType `db:"msg_type"`
	Body             []byte               `db:"body"` // proto-serialized MessageBody
	Status           MessageStatus        `db:"status"`
	ReplyToMessageID int64                `db:"reply_to_message_id"` // 0 = no reply
	ReplyContext     []byte               `db:"reply_context"`       // proto-serialized ReplyContext
	Metadata         map[string]string    `db:"metadata"`
	UpdatedAt        int64                `db:"updated_at"` // 0 = not modified; Unix ms (set on edit or recall)
	Edited           bool                 `db:"edited"`     // true if message was edited (not set for recalls)
	CreatedAt        int64                `db:"created_at"` // Unix ms
}

// UserMessageDelta represents a row in the user_message_deltas table.
type UserMessageDelta struct {
	UserID         int64       `db:"user_id"`
	ConversationID int64       `db:"conversation_id"`
	MessageID      int64       `db:"message_id"`
	OpType         DeltaOpType `db:"op_type"`
	DeltaBody      []byte      `db:"delta_body"` // replacement content (DeltaOpTypeUpdateStatus)
	UpdatedAt      int64       `db:"updated_at"` // Unix ms
}
