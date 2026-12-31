package storage

import (
	"fmt"

	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"google.golang.org/protobuf/proto"
)

// record keeps the wire representation identical across both drivers.
type record struct {
	id              int64
	sender          int32
	body            []byte
	replyID         int64
	root            *int64
	metadata        map[string]string
	updated         int64
	edited          bool
	created, client int64
}

func (r *record) fields() []any {
	return []any{&r.id, &r.sender, &r.body, &r.replyID, &r.root, &r.metadata, &r.updated, &r.edited, &r.created, &r.client}
}

const columns = "message_id, sender_id, body, reply_to_message_id, thread_root_id, metadata, updated_at, edited, created_at, client_message_id"

func (r *record) envelope(conversationID int64) (*sharedv1.MessageEnvelope, error) {
	env := &sharedv1.MessageEnvelope{
		ConversationId: conversationID, MessageId: r.id, SenderId: r.sender, Body: &sharedv1.MessageBody{}, Metadata: r.metadata, Edited: r.edited, CreatedAt: r.created, ClientMessageId: r.client,
	}
	if err := proto.Unmarshal(r.body, env.Body); err != nil {
		return nil, fmt.Errorf("decode message: %w", err)
	}
	if r.updated > 0 {
		env.UpdatedAt = &r.updated
	}
	if r.replyID > 0 {
		// Shared records must not carry another viewer's preview.
		env.ReplyTo = &sharedv1.ReplyContext{MessageId: r.replyID}
		env.ThreadRootId = r.root
	}
	return env, nil
}

const insertMessage = `INSERT INTO messages (
 conversation_id, message_id, sender_id, msg_type, body, status,
 reply_to_message_id, thread_root_id, metadata, updated_at, edited, created_at, client_message_id
) VALUES `

func messageArgs(env *sharedv1.MessageEnvelope) ([]any, error) {
	if env.GetBody() == nil {
		return nil, fmt.Errorf("message body is required")
	}
	body, err := proto.Marshal(env.Body)
	if err != nil {
		return nil, fmt.Errorf("marshal message: %w", err)
	}
	parent, root := env.ReplyTo.GetMessageId(), env.GetThreadRootId()
	if (env.ReplyTo == nil) != (env.ThreadRootId == nil) || (env.ReplyTo != nil && (root <= 0 || root > parent || parent >= env.MessageId)) {
		return nil, fmt.Errorf("invalid thread ancestry")
	}
	metadata := env.Metadata
	if metadata == nil {
		metadata = map[string]string{}
	}
	var status int8
	if env.Body.Type == sharedv1.MessageType_MESSAGE_TYPE_RECALLED {
		status = 1
	}
	return []any{env.ConversationId, env.MessageId, env.SenderId, int8(env.Body.Type), //nolint:gosec // CQL tinyint
		body, status, parent, env.ThreadRootId, metadata, env.GetUpdatedAt(), env.Edited, env.CreatedAt, env.ClientMessageId}, nil
}

func decodeUpdate(body []byte) (*sharedv1.SnUpdate, error) {
	u := &sharedv1.SnUpdate{}
	if err := proto.Unmarshal(body, u); err != nil {
		return nil, fmt.Errorf("decode update: %w", err)
	}
	if msg := u.GetMessageEnvelope(); msg != nil && msg.ReplyTo != nil {
		msg.ReplyTo = &sharedv1.ReplyContext{MessageId: msg.ReplyTo.MessageId}
	}
	return u, nil
}
