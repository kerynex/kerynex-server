package message

import (
	"context"

	shared "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/middleware"
	"github.com/kerynex/kerynex-server/internal/storage"
)

func asAgent(ctx context.Context) bool {
	actor, _ := middleware.FromContext(ctx)
	return actor.TokenType == middleware.TokenTypeAgent
}

// RedactUnavailable checks committed tombstones before asynchronous storage catches up.
// Join by the complete conversation/message pair and preserve order across mixed pages.
func (r *Repository) RedactUnavailable(ctx context.Context, messages []*shared.MessageEnvelope) error {
	if len(messages) == 0 {
		return nil
	}
	chats, ids, senders := make([]int64, len(messages)), make([]int64, len(messages)), make([]int32, len(messages))
	for i, m := range messages {
		chats[i], ids[i], senders[i] = m.ConversationId, m.MessageId, m.SenderId
	}
	rows, err := r.pg.Query(ctx, `SELECT x.ord FROM unnest($1::bigint[],$2::bigint[],$3::int[]) WITH ORDINALITY AS x(chat,msg,sender,ord)
 LEFT JOIN users u ON u.id=x.sender
 LEFT JOIN message_reaction_state s ON s.conversation_id=x.chat AND s.message_id=x.msg
 WHERE u.retired OR s.closed`, chats, ids, senders)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var ord int64
		if err := rows.Scan(&ord); err != nil {
			return err
		}
		m := messages[ord-1]
		if m.Body.GetRecalled() == nil {
			storage.Redact(m, m.CreatedAt)
		}
	}
	return rows.Err()
}

// Continue through sparse pages. A hidden row cannot consume a visible slot.
func (r *Repository) authorizedHistory(ctx context.Context, uid int32, conv int64, w storage.Window) ([]*shared.MessageEnvelope, error) {
	if !asAgent(ctx) {
		rows, err := r.History(ctx, uid, conv, w)
		if err != nil || len(rows) == 0 {
			return rows, err
		}
		if err := r.RedactUnavailable(ctx, rows); err != nil {
			return nil, err
		}
		return rows, nil
	}
	limit := w.Limit
	w.Limit = max(limit, 100)
	var result []*shared.MessageEnvelope
	for w.Through > w.After {
		batch, err := r.History(ctx, uid, conv, w)
		if err != nil {
			return nil, err
		}
		if err := r.RedactUnavailable(ctx, batch); err != nil {
			return nil, err
		}
		visible, err := storage.AgentPage(ctx, r.pg, uid, conv, batch)
		if err != nil {
			return nil, err
		}
		result = append(result, visible...)
		if len(result) >= limit {
			return result[:limit], nil
		}
		if len(batch) < w.Limit {
			break
		}
		last := batch[len(batch)-1].MessageId
		if w.Forward {
			w.After = last
		} else {
			w.Through = last - 1
		}
	}
	return result, nil
}
