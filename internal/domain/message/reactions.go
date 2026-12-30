package message

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/model"
	natsv1 "github.com/kerynex/kerynex-server/pkg/proto/interservice/nats/v1"
	"github.com/kerynex/kerynex-x/kxlog"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

type reactionQuerier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

// reactionViews uses a single MVCC statement so counts, selections and revisions agree.
func reactionViews(ctx context.Context, q reactionQuerier, userID int32, conversationID int64, ids []int64) (map[int64]*sharedv1.MessageReactionView, error) {
	views := make(map[int64]*sharedv1.MessageReactionView, len(ids))
	for _, id := range ids {
		views[id] = &sharedv1.MessageReactionView{State: &sharedv1.MessageReactions{ConversationId: conversationID, MessageId: id}}
	}
	rows, err := q.Query(ctx, `SELECT s.message_id, s.revision, r.emoji, COUNT(r.user_id)::integer, COALESCE(BOOL_OR(r.user_id=$3),false)
        FROM message_reaction_state s LEFT JOIN message_reactions r USING(conversation_id,message_id)
        WHERE s.conversation_id=$1 AND s.message_id=ANY($2)
        GROUP BY s.message_id,s.revision,r.emoji ORDER BY s.message_id,r.emoji`, conversationID, ids, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, revision int64
		var emoji *string
		var count int32
		var selected bool
		if err = rows.Scan(&id, &revision, &emoji, &count, &selected); err != nil {
			return nil, err
		}
		v := views[id]
		v.State.Revision = revision
		if emoji != nil && count > 0 {
			v.State.Counts = append(v.State.Counts, &sharedv1.ReactionCount{Emoji: *emoji, Count: count})
			if selected {
				v.SelectedEmojis = append(v.SelectedEmojis, *emoji)
			}
		}
	}
	return views, rows.Err()
}

func (s *Service) hydrateReactions(ctx context.Context, userID int32, conversationID int64, messages []*sharedv1.MessageEnvelope) error {
	ids := make([]int64, 0, len(messages))
	for _, m := range messages {
		ids = append(ids, m.MessageId)
	}
	if len(ids) == 0 {
		return nil
	}
	views, err := reactionViews(ctx, s.repo.pg, userID, conversationID, ids)
	if err != nil {
		return err
	}
	for _, m := range messages {
		m.Reactions = views[m.MessageId]
	}
	return nil
}

func (s *Service) reactionMessage(ctx context.Context, userID int32, conversationID, messageID int64) (*sharedv1.MessageEnvelope, error) {
	allowed, err := s.repo.CanSend(ctx, conversationID, userID)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, kxerr.ErrNotConversationMember
	}
	msg, err := s.repo.visibleMessage(ctx, userID, conversationID, messageID)
	if err != nil {
		return nil, err
	}
	if msg == nil {
		return nil, kxerr.ErrMessageNotFound
	}
	if msg.GetBody().GetType() == sharedv1.MessageType_MESSAGE_TYPE_RECALLED {
		return nil, kxerr.ErrMessageAlreadyRecalled
	}
	if msg.GetBody().GetType() == sharedv1.MessageType_MESSAGE_TYPE_GROUP {
		return nil, kxerr.ErrInvalidMessageType
	}
	return msg, nil
}

// SetReaction atomically persists explicit desired state and reliable fan-out tasks.
func (s *Service) SetReaction(ctx context.Context, userID int32, conversationID, messageID int64, emoji string, present bool) (*sharedv1.MessageReactionView, error) {
	if present && (!s.reactions.Enabled || !slices.Contains(s.reactions.Emojis, emoji)) {
		return nil, kxerr.ErrInvalidReaction
	}
	msg, err := s.reactionMessage(ctx, userID, conversationID, messageID)
	if err != nil {
		return nil, err
	}
	return s.persistReaction(ctx, userID, msg, emoji, present)
}

func (s *Service) persistReaction(ctx context.Context, userID int32, msg *sharedv1.MessageEnvelope, emoji string, present bool) (*sharedv1.MessageReactionView, error) {
	conversationID, messageID := msg.ConversationId, msg.MessageId
	tx, err := s.repo.pg.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The initial permission check precedes this transaction. Hold the
	// membership and group rows until the mutation and outbox writes commit.
	if model.ConversationType(conversationID) == sharedv1.ConversationType_CONVERSATION_TYPE_GROUP {
		var member int32
		err = tx.QueryRow(ctx, `SELECT gm.user_id FROM group_members gm
            JOIN groups g ON g.id = gm.group_id
            WHERE gm.group_id = $1::bigint AND gm.user_id = $2 AND g.status = $3
            FOR SHARE OF g, gm`, conversationID, userID, int16(sharedv1.GroupStatus_GROUP_STATUS_NORMAL)).Scan(&member)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, kxerr.ErrNotConversationMember
		}
		if err != nil {
			return nil, fmt.Errorf("lock reaction membership: %w", err)
		}
	}
	if _, err = tx.Exec(ctx, `INSERT INTO message_reaction_state(conversation_id,message_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, conversationID, messageID); err != nil {
		return nil, err
	}
	var closed bool
	if err = tx.QueryRow(ctx, `SELECT closed FROM message_reaction_state WHERE conversation_id=$1 AND message_id=$2 FOR UPDATE`, conversationID, messageID).Scan(&closed); err != nil {
		return nil, err
	}
	if closed {
		return nil, kxerr.ErrMessageAlreadyRecalled
	}
	var exists bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM message_reactions WHERE conversation_id=$1 AND message_id=$2 AND user_id=$3 AND emoji=$4)`, conversationID, messageID, userID, emoji).Scan(&exists); err != nil {
		return nil, err
	}
	changed := exists != present
	if changed {
		if present {
			var count int32
			if err = tx.QueryRow(ctx, `SELECT COUNT(*) FROM message_reactions WHERE conversation_id=$1 AND message_id=$2 AND user_id=$3`, conversationID, messageID, userID).Scan(&count); err != nil {
				return nil, err
			}
			if count >= s.reactions.MaxPerUser {
				return nil, kxerr.ErrReactionLimit
			}
			_, err = tx.Exec(ctx, `INSERT INTO message_reactions(conversation_id,message_id,user_id,emoji,created_at) VALUES($1,$2,$3,$4,$5)`, conversationID, messageID, userID, emoji, time.Now().UnixMilli())
		} else {
			_, err = tx.Exec(ctx, `DELETE FROM message_reactions WHERE conversation_id=$1 AND message_id=$2 AND user_id=$3 AND emoji=$4`, conversationID, messageID, userID, emoji)
		}
		if err != nil {
			return nil, err
		}
		if _, err = tx.Exec(ctx, `UPDATE message_reaction_state SET revision=revision+1 WHERE conversation_id=$1 AND message_id=$2`, conversationID, messageID); err != nil {
			return nil, err
		}
	}
	views, err := reactionViews(ctx, tx, userID, conversationID, []int64{messageID})
	if err != nil {
		return nil, err
	}
	view := views[messageID]
	if changed {
		event := &sharedv1.MessageReactionsChangedEvent{State: view.State, ActorId: userID, Emoji: emoji, Present: present, CreatedAt: time.Now().UnixMilli(), MessageSenderId: msg.SenderId, ActorSelectedEmojis: view.SelectedEmojis}
		if err = enqueueReactionEvent(ctx, tx, event); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return view, nil
}

func enqueueReactionEvent(ctx context.Context, tx pgx.Tx, event *sharedv1.MessageReactionsChangedEvent) error {
	update := &sharedv1.SnUpdate{Update: &sharedv1.SnUpdate_MessageReactionsChanged{MessageReactionsChanged: event}}
	payload, err := proto.Marshal(update)
	if err != nil {
		return err
	}
	a, b := model.ConversationUserIDs(event.State.ConversationId)
	if a != 0 {
		_, err = tx.Exec(ctx, `INSERT INTO message_reaction_outbox(user_id,conversation_id,payload,created_at) SELECT unnest($1::integer[]),$2,$3,$4`, []int32{a, b}, event.State.ConversationId, payload, time.Now().UnixMilli())
	} else {
		_, err = tx.Exec(ctx, `INSERT INTO message_reaction_outbox(user_id, conversation_id, payload, created_at)
            SELECT user_id, group_id::bigint, $2, $3 FROM group_members WHERE group_id = $1::bigint`, event.State.ConversationId, payload, time.Now().UnixMilli())
	}
	return err
}

// ListReactors returns a bounded stable user-ID cursor page.
func (s *Service) ListReactors(ctx context.Context, userID int32, conversationID, messageID int64, emoji string, after int32, limit int) ([]int32, bool, error) {
	if _, err := s.reactionMessage(ctx, userID, conversationID, messageID); err != nil {
		return nil, false, err
	}
	if limit <= 0 {
		limit = 30
	}
	rows, err := s.repo.pg.Query(ctx, `SELECT user_id FROM message_reactions WHERE conversation_id=$1 AND message_id=$2 AND emoji=$3 AND user_id>$4 ORDER BY user_id LIMIT $5`, conversationID, messageID, emoji, after, limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	ids := make([]int32, 0, limit+1)
	for rows.Next() {
		var id int32
		if err = rows.Scan(&id); err != nil {
			return nil, false, err
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		return nil, false, err
	}
	more := len(ids) > limit
	if more {
		ids = ids[:limit]
	}
	return ids, more, nil
}

// queueRecall closes reaction writes atomically with the durable recall command.
func (s *Service) queueRecall(ctx context.Context, event *natsv1.MessageEvent) error {
	env := event.Envelope
	tx, err := s.repo.pg.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	result, err := tx.Exec(ctx, `INSERT INTO message_reaction_state(conversation_id,message_id,closed,revision)
 VALUES($1,$2,true,1) ON CONFLICT(conversation_id,message_id)
 DO UPDATE SET closed=true,revision=message_reaction_state.revision+1
 WHERE NOT message_reaction_state.closed`, env.ConversationId, env.MessageId)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return kxerr.ErrMessageAlreadyRecalled
	}
	if _, err = tx.Exec(ctx, `DELETE FROM message_reactions WHERE conversation_id=$1 AND message_id=$2`, env.ConversationId, env.MessageId); err != nil {
		return err
	}
	views, err := reactionViews(ctx, tx, env.SenderId, env.ConversationId, []int64{env.MessageId})
	if err != nil {
		return err
	}
	if err = enqueueReactionEvent(ctx, tx, &sharedv1.MessageReactionsChangedEvent{State: views[env.MessageId].State, CreatedAt: time.Now().UnixMilli(), MessageSenderId: env.SenderId}); err != nil {
		return err
	}
	payload, err := proto.Marshal(event)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO message_reaction_outbox(conversation_id,payload,is_message,created_at) VALUES($1,$2,true,$3)`, env.ConversationId, payload, time.Now().UnixMilli()); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// DrainReactionOutbox publishes a bounded batch. Failed publication rolls back;
// duplicate delivery is safe because clients merge monotonic reaction revisions.
func (s *Service) DrainReactionOutbox(ctx context.Context) error {
	tx, err := s.repo.pg.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, `SELECT id,user_id,conversation_id,payload,is_message FROM message_reaction_outbox ORDER BY id LIMIT 50 FOR UPDATE SKIP LOCKED`)
	if err != nil {
		return err
	}
	type task struct {
		id      int64
		user    int32
		conv    int64
		payload []byte
		message bool
	}
	tasks := []task{}
	for rows.Next() {
		var t task
		if err = rows.Scan(&t.id, &t.user, &t.conv, &t.payload, &t.message); err != nil {
			rows.Close()
			return err
		}
		tasks = append(tasks, t)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	for _, t := range tasks {
		if t.message {
			event := &natsv1.MessageEvent{}
			if err = proto.Unmarshal(t.payload, event); err == nil {
				err = s.pub.PublishMessage(ctx, t.conv, event)
			}
		} else {
			update := &sharedv1.SnUpdate{}
			if err = proto.Unmarshal(t.payload, update); err == nil {
				err = s.pub.PublishUpdate(ctx, t.user, &natsv1.UpdateEvent{UserId: t.user, Update: update})
			}
		}
		if err != nil {
			return fmt.Errorf("publish reaction outbox: %w", err)
		}
		if _, err = tx.Exec(ctx, `DELETE FROM message_reaction_outbox WHERE id=$1`, t.id); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// RunReactionOutbox continues retrying durable events across process restarts.
func (s *Service) RunReactionOutbox(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			attempt, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := s.DrainReactionOutbox(attempt)
			cancel()
			if err != nil && !errors.Is(err, context.Canceled) {
				kxlog.Error("reaction outbox retry", zap.Error(err))
			}
		}
	}
}
