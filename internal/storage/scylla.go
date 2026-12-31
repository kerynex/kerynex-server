package storage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/gocql/gocql"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
)

func (r scylla) UpsertMessage(ctx context.Context, env *sharedv1.MessageEnvelope) error {
	args, err := messageArgs(env)
	if err != nil {
		return err
	}
	applied, err := r.session.Query(insertMessage+"(?,?,?,?,?,?,?,?,?,?,?,?,?) IF NOT EXISTS", args...).WithContext(ctx).MapScanCAS(map[string]any{})
	if err != nil || applied {
		return err
	}
	applied, err = r.session.Query(`UPDATE messages SET msg_type=?,body=?,status=?,
        metadata=?,updated_at=?,edited=?,created_at=? WHERE conversation_id=? AND message_id=?
        IF sender_id=? AND client_message_id=? AND reply_to_message_id=? AND thread_root_id=?`,
		args[3], args[4], args[5], args[8], args[9], args[10], args[11],
		env.ConversationId, env.MessageId, env.SenderId, env.ClientMessageId, args[6], args[7]).WithContext(ctx).MapScanCAS(map[string]any{})
	if err == nil && !applied {
		return fmt.Errorf("message identity conflict")
	}
	return err
}

func (r scylla) GetMessage(ctx context.Context, conv, id int64) (*sharedv1.MessageEnvelope, error) {
	var row record
	err := r.session.Query("SELECT "+columns+" FROM messages WHERE conversation_id=? AND message_id=?", conv, id).WithContext(ctx).Scan(row.fields()...)
	if errors.Is(err, gocql.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get message: %w", err)
	}
	return row.envelope(conv)
}

// CQL cannot anti-join deletion deltas. Advance the cursor over the raw
// rows, including hidden ones, until there are enough visible messages.
func (r scylla) History(ctx context.Context, user int32, conv int64, w Window) ([]*sharedv1.MessageEnvelope, error) {
	q := "SELECT " + columns + " FROM messages WHERE conversation_id=?"
	args := []any{conv}
	if w.ThreadRootID > 0 {
		q = "SELECT message_id FROM messages_by_thread WHERE conversation_id=? AND thread_root_id=?"
		args = append(args, w.ThreadRootID)
	}
	q += " AND message_id>? AND message_id<=? ORDER BY message_id"
	if w.Forward {
		q += " ASC LIMIT ?"
	} else {
		q += " DESC LIMIT ?"
	}
	var out []*sharedv1.MessageEnvelope
	for len(out) < w.Limit && w.Through > w.After {
		it := r.session.Query(q, append(args, w.After, w.Through, w.Limit)...).WithContext(ctx).Iter()
		var ids []int64
		var rows []record
		for {
			var rec record
			fields := rec.fields()
			if w.ThreadRootID > 0 {
				fields = fields[:1]
			}
			if !it.Scan(fields...) {
				break
			}
			ids = append(ids, rec.id)
			rows = append(rows, rec)
		}
		if err := it.Close(); err != nil {
			return nil, fmt.Errorf("message history: %w", err)
		}
		var visible map[int64]*sharedv1.MessageEnvelope
		var err error
		if w.ThreadRootID > 0 {
			visible, err = r.VisibleByIDs(ctx, user, conv, ids)
		} else {
			visible, err = r.decodeVisible(ctx, user, conv, ids, rows)
		}
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			env := visible[id]
			if env == nil || (w.ThreadRootID > 0 && env.GetThreadRootId() != w.ThreadRootID) {
				continue
			}
			out = append(out, env)
			if len(out) == w.Limit {
				return out, nil
			}
		}
		if len(ids) < w.Limit {
			break
		}
		last := ids[len(ids)-1]
		if w.Forward {
			w.After = last
		} else {
			w.Through = last - 1
		}
	}
	return out, nil
}

// VisibleByIDs reads canonical rows, never a second copy of the message body.
func (r scylla) VisibleByIDs(ctx context.Context, user int32, conv int64, ids []int64) (map[int64]*sharedv1.MessageEnvelope, error) {
	rows := make([]record, 0, len(ids))
	for chunk := range slices.Chunk(ids, 100) {
		it := r.session.Query("SELECT "+columns+" FROM messages WHERE conversation_id=? AND message_id IN ?", conv, chunk).WithContext(ctx).Iter()
		for {
			var row record
			if !it.Scan(row.fields()...) {
				break
			}
			rows = append(rows, row)
		}
		if err := it.Close(); err != nil {
			return nil, err
		}
	}
	return r.decodeVisible(ctx, user, conv, ids, rows)
}

func (r scylla) decodeVisible(ctx context.Context, user int32, conv int64, ids []int64, rows []record) (map[int64]*sharedv1.MessageEnvelope, error) {
	deleted, err := r.queryDeletedMessageIDs(ctx, user, conv, ids)
	if err != nil {
		return nil, err
	}
	result := make(map[int64]*sharedv1.MessageEnvelope, len(rows))
	for i := range rows {
		row := &rows[i]
		if deleted[row.id] {
			continue
		}
		env, err := row.envelope(conv)
		if err != nil {
			return nil, err
		}
		result[row.id] = env
	}
	return result, nil
}

// queryDeletedMessageIDs returns a set of message IDs that the user
// has individually deleted (op_type=1 DELETE in user_message_deltas).
func (r scylla) queryDeletedMessageIDs(ctx context.Context, userID int32, conversationID int64, messageIDs []int64) (map[int64]bool, error) {
	if len(messageIDs) == 0 {
		return nil, nil
	}
	// Read only the requested primary keys. The operation is not a clustering column.
	q := `SELECT message_id, op_type FROM user_message_deltas
 WHERE user_id = ? AND conversation_id = ? AND message_id IN ?`
	deleted := make(map[int64]bool)
	// A page may include an extra message for pagination. Keep IN lists within Scylla's default limit.
	const maxIDsPerQuery = 100
	for ids := range slices.Chunk(messageIDs, maxIDsPerQuery) {
		iter := r.session.Query(q, int64(userID), conversationID, ids).WithContext(ctx).Iter()
		var mid int64
		var op int8
		for iter.Scan(&mid, &op) {
			if op == 1 {
				deleted[mid] = true
			}
		}
		if err := iter.Close(); err != nil {
			return nil, fmt.Errorf("read message deltas: %w", err)
		}
	}
	return deleted, nil
}

// DeleteUserMessages inserts DELETE deltas for specific messages.
func (r scylla) DeleteUserMessages(ctx context.Context, userID int32, conversationID int64, messageIDs []int64) (int32, error) {
	now := time.Now().UnixMilli()
	batch := r.session.NewBatch(gocql.UnloggedBatch).WithContext(ctx)
	for _, mid := range messageIDs {
		batch.Query(`INSERT INTO user_message_deltas (user_id, conversation_id, message_id, op_type, updated_at)
			VALUES (?, ?, ?, 1, ?)`, int64(userID), conversationID, mid, now)
	}
	if err := r.session.ExecuteBatch(batch); err != nil {
		return 0, fmt.Errorf("delete user messages: %w", err)
	}
	return int32(len(messageIDs)), nil //nolint:gosec
}

// GetCurrentSN returns the latest sn for a user from ScyllaDB.
// Returns 0 if no sn has been allocated yet.
func (r scylla) GetCurrentSN(ctx context.Context, userID int32) (int32, error) {
	var maxSN int
	err := r.session.Query(
		`SELECT sn FROM user_updates WHERE user_id = ? ORDER BY sn DESC LIMIT 1`, int64(userID),
	).WithContext(ctx).Scan(&maxSN)
	if errors.Is(err, gocql.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("get current sn: %w", err)
	}
	return int32(maxSN), nil //nolint:gosec
}

// GetDifference returns SnUpdates after the given sn for a user.
// Returns at most maxBatch+1 rows so the caller can detect hasMore.
func (r scylla) GetDifference(ctx context.Context, userID int32, afterSN int32, maxBatch int) ([]*sharedv1.SnUpdate, error) {
	q := `SELECT body FROM user_updates WHERE user_id = ? AND sn > ? ORDER BY sn ASC LIMIT ?`
	iter := r.session.Query(q, int64(userID), int(afterSN), maxBatch+1).WithContext(ctx).Iter()

	var updates []*sharedv1.SnUpdate
	for {
		var body []byte
		if !iter.Scan(&body) {
			break
		}
		u, err := decodeUpdate(body)
		if err != nil {
			_ = iter.Close()
			return nil, err
		}
		updates = append(updates, u)
	}
	if err := iter.Close(); err != nil {
		return nil, fmt.Errorf("get difference: %w", err)
	}
	return updates, nil
}

func (r scylla) InsertUpdate(ctx context.Context, user, sn int32, body []byte) (bool, error) {
	return r.session.Query("INSERT INTO user_updates (user_id,sn,body,created_at) VALUES (?,?,?,?) IF NOT EXISTS", int64(user), int(sn), body, time.Now().UnixMilli()).WithContext(ctx).MapScanCAS(map[string]any{})
}
