package message

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	api "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	shared "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/middleware"
	"github.com/kerynex/kerynex-x/kxlog"
)

type replyReservation struct {
	owner                                    int32
	chat, source, task, version, taskVersion int64
	id, client, created                      int64
}

// Recheck the exact reviewed snapshot under the same locks on every send.
// No copy of message text or of the task proposal is kept in the queue.
func (p replyReservation) preview(ctx context.Context, tx pgx.Tx) (string, error) {
	var id int64
	err := tx.QueryRow(ctx, `SELECT task_id FROM follow_ups WHERE user_id=$1 AND conversation_id=$2 AND message_id=$3
 AND version=$4 AND NOT completed AND task_id=$5 FOR UPDATE`, p.owner, p.chat, p.source, p.version, p.task).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", kxerr.ErrGrantDenied
	}
	if err != nil {
		return "", err
	}
	t, err := loadTask(ctx, tx, id, p.owner)
	if err != nil {
		return "", err
	}
	if t.OwnerId != p.owner || t.ConversationId != p.chat || t.MessageId != p.source || t.Version != p.taskVersion || t.State != taskSucceeded || t.Proposal.GetContent() == "" {
		return "", kxerr.ErrGrantDenied
	}
	grant, err := taskPermission(ctx, tx, id, p.owner)
	if err != nil {
		return "", err
	}
	now, err := taskTime(ctx, tx)
	if err != nil {
		return "", err
	}
	if grant == nil || grant.ExpiresAt <= now || grant.OwnerId != p.owner || grant.ConversationId != p.chat || grant.MessageId != p.source {
		return "", kxerr.ErrGrantDenied
	}
	return t.Proposal.Content, nil
}

// PublishFollowUp binds exactly one durable message identity to a confirmation.
// Even a lost acknowledgement or a recreated follow-up cannot allocate another.
func (h Workspace) PublishFollowUp(ctx context.Context, r *connect.Request[api.PublishFollowUpRequest]) (*connect.Response[api.PublishFollowUpResponse], error) {
	q := r.Msg
	p := replyReservation{owner: middleware.MustFromContext(ctx).UserID, chat: q.ConversationId, source: q.MessageId, task: q.TaskId, version: q.Version, taskVersion: q.TaskVersion}
	s := h.Messages
	src, err := s.GetMessage(ctx, p.owner, p.chat, p.source)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	if src.SenderId != p.owner || src.Body.GetRecalled() != nil {
		return nil, kxerr.ToConnect(kxerr.ErrGrantDenied)
	}
	out := new(api.PublishFollowUpResponse)
	var content string
	err = pgx.BeginFunc(ctx, s.repo.pg, func(tx pgx.Tx) error {
		text, err := p.preview(ctx, tx)
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, "SELECT message_id FROM follow_up_posts WHERE task_id=$1", p.task).Scan(&out.MessageId)
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		p.id, err = s.repo.allocateID(ctx, tx, p.chat)
		if err != nil {
			return err
		}
		p.created, err = taskTime(ctx, tx)
		if err != nil {
			return err
		}
		p.client = rand.Int64N(1<<62) + 1
		content = text
		_, err = tx.Exec(ctx, `INSERT INTO follow_up_posts(task_id,source_id,follow_version,task_version,reserved_id,client_id,created_at)
 VALUES($1,$2,$3,$4,$5,$6,$7)`, p.task, p.source, p.version, p.taskVersion, p.id, p.client, p.created)
		return err
	})
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	if content != "" {
		err = s.dispatchReply(ctx, p, content)
		if err == nil {
			out.MessageId = p.id
		} else if errors.Is(err, kxerr.ErrNotConversationMember) || errors.Is(err, kxerr.ErrMessageNotFound) || errors.Is(err, kxerr.ErrMessageAlreadyRecalled) || errors.Is(err, kxerr.ErrSendBlocked) {
			return nil, kxerr.ToConnect(err)
		}
	}
	return connect.NewResponse(out), nil
}

func (s *Service) dispatchReply(ctx context.Context, p replyReservation, content string) error {
	sent, err := s.SendMessage(ctx, p.owner, &SendMessageParams{
		reservedID: p.id, reservedAt: p.created, ConversationID: p.chat, ClientMessageID: p.client, ReplyToMessageID: &p.source,
		Body: &shared.MessageBody{Type: shared.MessageType_MESSAGE_TYPE_TEXT, Content: &shared.MessageBody_Text{Text: &shared.TextContent{Text: content}}},
	})
	if err != nil {
		return err
	}
	if sent.MessageId != p.id {
		return errors.New("reply receipt mismatch")
	}
	return s.recordReply(ctx, p)
}

func (s *Service) recordReply(ctx context.Context, p replyReservation) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_, err := s.repo.pg.Exec(ctx, `UPDATE follow_up_posts SET message_id=reserved_id,retry_at=NULL WHERE task_id=$1 AND reserved_id=$2`, p.task, p.id)
	return err
}

// Reconcile from the physical store before retrying. A late receipt is safe to
// record after revocation, but no new send is allowed without live permission.
func (s *Service) reconcileReply(ctx context.Context, p replyReservation) error {
	msg, err := s.repo.GetMessage(ctx, p.chat, p.id)
	if err != nil {
		return err
	}
	if msg != nil {
		if msg.SenderId != p.owner || msg.ClientMessageId != p.client || msg.ReplyTo.GetMessageId() != p.source {
			return errors.New("reply identity mismatch")
		}
		return s.recordReply(ctx, p)
	}
	// Do not replay old approvals outside the broker deduplication window.
	if time.Since(time.UnixMilli(p.created)) >= 90*time.Second {
		_, err = s.repo.pg.Exec(ctx, `UPDATE follow_up_posts SET retry_at=CASE WHEN created_at > extract(epoch from now()-interval '24 hours')*1000 THEN now()+interval '5 minutes' END WHERE task_id=$1 AND message_id=0`, p.task)
		return err
	}
	var text string
	err = pgx.BeginFunc(ctx, s.repo.pg, func(tx pgx.Tx) error {
		var e error
		text, e = p.preview(ctx, tx)
		return e
	})
	if err != nil {
		return err
	}
	return s.dispatchReply(ctx, p, text)
}

// Lease one bounded batch across API instances. A crash leaves the lease to
// expire. The caller's request and the background loop share the same ID.
func (s *Service) reconcileBatch(ctx context.Context) error {
	rows, err := s.repo.pg.Query(ctx, `WITH due AS (
 SELECT task_id FROM follow_up_posts WHERE message_id=0 AND retry_at<=now()
 ORDER BY retry_at LIMIT 8 FOR UPDATE SKIP LOCKED)
 UPDATE follow_up_posts p SET retry_at=now()+interval '15 seconds'
 FROM due d,agent_tasks t WHERE p.task_id=d.task_id AND t.id=d.task_id
 RETURNING t.owner_id,t.conversation_id,p.source_id,p.task_id,p.follow_version,p.task_version,p.reserved_id,p.client_id,p.created_at`)
	if err != nil {
		return err
	}
	posts, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (replyReservation, error) {
		var p replyReservation
		err := row.Scan(&p.owner, &p.chat, &p.source, &p.task, &p.version, &p.taskVersion, &p.id, &p.client, &p.created)
		return p, err
	})
	if err != nil {
		return err
	}
	var failures error
	for _, p := range posts {
		if err := s.reconcileReply(ctx, p); err != nil && !errors.Is(err, kxerr.ErrGrantDenied) {
			failures = errors.Join(failures, err)
		}
	}
	return failures
}

func (s *Service) RunFollowUpReconciliation(ctx context.Context) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			work, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := s.reconcileBatch(work)
			cancel()
			if err != nil && ctx.Err() == nil {
				kxlog.Warn("follow-up receipt reconciliation deferred")
			}
		}
	}
}
