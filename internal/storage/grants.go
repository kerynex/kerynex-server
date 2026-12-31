package storage

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
	shared "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
)

// AgentVisible checks a message again at delivery. Non-message membership
// events and explicitly submitted card actions have separate access rules.
func AgentVisible(ctx context.Context, pg *pgxpool.Pool, agent int32, m *shared.MessageEnvelope) (bool, error) {
	if m == nil {
		return true, nil
	}
	rows, err := AgentPage(ctx, pg, agent, m.ConversationId, []*shared.MessageEnvelope{m})
	return len(rows) == 1, err
}

func publicToAgent(agent int32, m *shared.MessageEnvelope) bool {
	return m.SenderId == agent || (m.SenderId == 0 && m.Body.GetGroup() != nil) || m.Body.GetRecalled() != nil
}

// AgentPage checks an entire storage page in one query, preserving its order.
// An ID alone never authorizes a different author, revision or attachment.
func AgentPage(ctx context.Context, pg *pgxpool.Pool, agent int32, conv int64, messages []*shared.MessageEnvelope) ([]*shared.MessageEnvelope, error) {
	ids := make([]int64, 0, len(messages))
	for _, m := range messages {
		if m != nil && m.ConversationId == conv && !publicToAgent(agent, m) {
			ids = append(ids, m.MessageId)
		}
	}
	type permission struct {
		owner      int32
		revision   int64
		attachment bool
	}
	allowed := make(map[int64]permission)
	if len(ids) > 0 && pg != nil {
		rows, err := pg.Query(ctx, `SELECT message_id,owner_id,revision,attachment FROM agent_grants g JOIN agent_profiles a ON a.user_id=g.agent_id AND a.status=1
 WHERE g.agent_id=$1 AND g.conversation_id=$2 AND g.message_id=ANY($3) AND expires_at>now()
 AND NOT EXISTS (SELECT 1 FROM blocked_users WHERE (user_id=$1 AND blocked_user_id=g.owner_id) OR (user_id=g.owner_id AND blocked_user_id=$1))
 AND NOT EXISTS (SELECT 1 FROM sending_restrictions WHERE user_id IN (g.owner_id,g.agent_id))
 AND (($2::bigint>2147483647 AND EXISTS(SELECT 1 FROM contacts WHERE user_id=g.owner_id AND contact_user_id=$1)
 AND EXISTS(SELECT 1 FROM contacts WHERE user_id=$1 AND contact_user_id=g.owner_id))
 OR EXISTS(SELECT 1 FROM groups t JOIN group_members x ON t.id=x.group_id JOIN group_members y ON y.group_id=t.id
 WHERE t.id=$2::bigint AND t.status=1 AND x.user_id=$1 AND y.user_id=g.owner_id))`, agent, conv, ids)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var p permission
			var id int64
			if err := rows.Scan(&id, &p.owner, &p.revision, &p.attachment); err != nil {
				return nil, err
			}
			allowed[id] = p
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	var result []*shared.MessageEnvelope
	for _, m := range messages {
		if m == nil || m.ConversationId != conv {
			continue
		}
		b := m.Body
		media := b.GetFile() != nil || b.GetImage() != nil || b.GetAudio() != nil || b.GetVideo() != nil
		p, ok := allowed[m.MessageId]
		if publicToAgent(agent, m) || (ok && p.owner == m.SenderId && p.revision == m.GetUpdatedAt() && (!media || p.attachment)) {
			result = append(result, m)
		}
	}
	return result, nil
}
