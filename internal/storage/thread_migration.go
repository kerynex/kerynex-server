package storage

import (
	"context"
	"fmt"

	"github.com/gocql/gocql"
)

// BackfillThreadRoots runs offline after the Scylla schema migration.
// Only key columns are scanned. Parents precede children in each partition,
// so a nested reply needs one parent lookup regardless of the thread depth.
func BackfillThreadRoots(ctx context.Context, session *gocql.Session) (int64, error) {
	it := session.Query("SELECT DISTINCT conversation_id FROM messages").WithContext(ctx).PageSize(256).Iter()
	var conv, count int64
	for it.Scan(&conv) {
		n, err := backfillConversation(ctx, session, conv)
		count += n
		if err != nil {
			_ = it.Close()
			return count, fmt.Errorf("conversation %d: %w", conv, err)
		}
	}
	return count, it.Close()
}

func backfillConversation(ctx context.Context, session *gocql.Session, conv int64) (int64, error) {
	rows := session.Query(`SELECT message_id, reply_to_message_id, thread_root_id FROM messages
        WHERE conversation_id=? ORDER BY message_id ASC`, conv).WithContext(ctx).PageSize(256).Iter()
	var count, id, parent int64
	var existing *int64
	for rows.Scan(&id, &parent, &existing) {
		if parent == 0 || existing != nil {
			continue
		}
		if parent < 0 || parent >= id {
			_ = rows.Close()
			return count, fmt.Errorf("invalid parent for message %d", id)
		}
		var ancestor int64
		var parentRoot *int64
		if err := session.Query(`SELECT reply_to_message_id, thread_root_id FROM messages
            WHERE conversation_id=? AND message_id=?`, conv, parent).WithContext(ctx).Scan(&ancestor, &parentRoot); err != nil {
			_ = rows.Close()
			return count, fmt.Errorf("read parent for message %d: %w", id, err)
		}
		root := parent
		if ancestor != 0 {
			if parentRoot == nil || *parentRoot <= 0 || *parentRoot >= parent {
				_ = rows.Close()
				return count, fmt.Errorf("invalid parent root for message %d", id)
			}
			root = *parentRoot
		}
		if err := session.Query("UPDATE messages SET thread_root_id=? WHERE conversation_id=? AND message_id=?", root, conv, id).WithContext(ctx).Exec(); err != nil {
			_ = rows.Close()
			return count, fmt.Errorf("index message %d: %w", id, err)
		}
		count++
	}
	return count, rows.Close()
}
