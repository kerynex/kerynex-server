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

// RedactRetired keeps read paths safe while the erasure worker is catching up.
func (r *Repository) RedactRetired(ctx context.Context, rows []*shared.MessageEnvelope) error {
	ids := make([]int32, 0, len(rows))
	for _, m := range rows {
		ids = append(ids, m.SenderId)
	}
	retired, err := storage.Retired(ctx, r.pg, ids)
	if err != nil {
		return err
	}
	for _, m := range rows {
		if retired[m.SenderId] && m.Body.GetRecalled() == nil {
			storage.Redact(m, m.CreatedAt)
		}
	}
	return nil
}

// Continue through sparse pages. A hidden row cannot consume a visible slot.
func (r *Repository) authorizedHistory(ctx context.Context, uid int32, conv int64, w storage.Window) ([]*shared.MessageEnvelope, error) {
	if !asAgent(ctx) {
		rows, err := r.History(ctx, uid, conv, w)
		if err != nil || len(rows) == 0 {
			return rows, err
		}
		if err := r.RedactRetired(ctx, rows); err != nil {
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
