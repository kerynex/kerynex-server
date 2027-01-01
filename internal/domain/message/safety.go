package message

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	api "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	shared "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/domain/auth"
	"github.com/kerynex/kerynex-server/internal/middleware"
	"github.com/kerynex/kerynex-server/internal/model"
	nats "github.com/kerynex/kerynex-server/pkg/proto/interservice/nats/v1"
	"github.com/kerynex/kerynex-x/kxlog"
)

type Safety struct {
	Auth     *auth.Service
	Messages *Service
}

func (h Safety) RequestAccountDeletion(ctx context.Context, _ *connect.Request[api.RequestAccountDeletionRequest]) (*connect.Response[api.RequestAccountDeletionResponse], error) {
	token, ttl, err := h.Auth.RequestDeletion(ctx, middleware.MustFromContext(ctx))
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&api.RequestAccountDeletionResponse{Challenge: token, ExpiresIn: ttl}), nil
}
func (h Safety) DeleteAccount(ctx context.Context, r *connect.Request[api.DeleteAccountRequest]) (*connect.Response[api.DeleteAccountResponse], error) {
	if err := h.Auth.DeleteAccount(ctx, middleware.MustFromContext(ctx), r.Msg.Challenge, r.Msg.Code); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&api.DeleteAccountResponse{}), nil
}

const receiptFields = "id,reason,status,response,(extract(epoch from created_at)*1000)::bigint,conversation_id,message_id"

func receipt(row pgx.Row) (*api.SafetyCase, error) {
	a := new(api.SafetyCase)
	err := row.Scan(&a.CaseId, &a.Reason, &a.Status, &a.Response, &a.CreatedAt, &a.ConversationId, &a.MessageId)
	return a, err
}

func (h Safety) submit(ctx context.Context, conv, mid int64, reason, detail string) (*api.SafetyCase, error) {
	uid := middleware.MustFromContext(ctx).UserID
	var subject *int32
	if mid > 0 {
		m, err := h.Messages.GetMessage(ctx, uid, conv, mid)
		if err != nil {
			return nil, err
		}
		if m.SenderId <= 0 || m.SenderId == uid || m.GetBody().GetRecalled() != nil {
			return nil, kxerr.ErrInvalidMessageType
		}
		subject = &m.SenderId
	}
	tx, err := h.Messages.repo.pg.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var used int
	if err = tx.QueryRow(ctx, "SELECT id FROM users WHERE id=$1 AND NOT retired FOR UPDATE", uid).Scan(&used); err != nil {
		return nil, err
	}
	if mid > 0 {
		a, err := receipt(tx.QueryRow(ctx, "SELECT "+receiptFields+" FROM safety_cases WHERE reporter=$1 AND conversation_id=$2 AND message_id=$3", uid, conv, mid))
		if !errors.Is(err, pgx.ErrNoRows) {
			return a, err
		}
	}
	if err = tx.QueryRow(ctx, "SELECT count(*) FROM safety_cases WHERE reporter=$1 AND reason<>'moderation_notice' AND created_at>now()-interval '1 hour'", uid).Scan(&used); err != nil {
		return nil, err
	}
	if used >= 20 {
		return nil, kxerr.ErrSafetyLimit
	}
	a, err := receipt(tx.QueryRow(ctx, `INSERT INTO safety_cases(reporter,subject_id,conversation_id,message_id,reason,detail,restriction_case_id)
 VALUES ($1,$2,$3,$4,$5,$6,CASE WHEN $5='support' THEN (SELECT case_id FROM sending_restrictions WHERE user_id=$1) END) RETURNING `+receiptFields, uid, subject, conv, mid, reason, detail))
	if err != nil {
		return nil, err
	}
	return a, tx.Commit(ctx)
}
func (h Safety) ReportMessage(ctx context.Context, r *connect.Request[api.ReportMessageRequest]) (*connect.Response[api.ReportMessageResponse], error) {
	m := r.Msg
	a, err := h.submit(ctx, m.ConversationId, m.MessageId, m.Reason, m.Detail)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&api.ReportMessageResponse{Receipt: a}), nil
}
func (h Safety) ContactSupport(ctx context.Context, r *connect.Request[api.ContactSupportRequest]) (*connect.Response[api.ContactSupportResponse], error) {
	a, err := h.submit(ctx, 0, 0, "support", r.Msg.Detail)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&api.ContactSupportResponse{Receipt: a}), nil
}
func (h Safety) ListCases(ctx context.Context, r *connect.Request[api.ListCasesRequest]) (*connect.Response[api.ListCasesResponse], error) {
	// Web support also covers compromised accounts. Only the receipt holder
	// may read those replies, even if a linked account still has live sessions.
	rows, err := h.Messages.repo.pg.Query(ctx, "SELECT "+receiptFields+" FROM safety_cases WHERE reporter=$1 AND reason<>'web_support' AND ($2::bigint=0 OR id<$2) ORDER BY id DESC LIMIT 50", middleware.MustFromContext(ctx).UserID, r.Msg.BeforeId)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*api.SafetyCase, error) { return receipt(row) })
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&api.ListCasesResponse{Cases: list}), nil
}

const grantFields = "id,owner_id,agent_id,conversation_id,message_id,attachment,(extract(epoch from expires_at)*1000)::bigint"

func grant(row pgx.Row) (*api.AgentGrant, error) {
	a := new(api.AgentGrant)
	err := row.Scan(&a.GrantId, &a.OwnerId, &a.AgentId, &a.ConversationId, &a.MessageId, &a.IncludeAttachment, &a.ExpiresAt)
	return a, err
}
func (h Safety) GrantAgentAccess(ctx context.Context, r *connect.Request[api.GrantAgentAccessRequest]) (*connect.Response[api.GrantAgentAccessResponse], error) {
	uid := middleware.MustFromContext(ctx).UserID
	q := r.Msg
	a, err := h.Messages.share(ctx, uid, q)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&api.GrantAgentAccessResponse{Grant: a}), nil
}
func (s *Service) share(ctx context.Context, uid int32, q *api.GrantAgentAccessRequest) (*api.AgentGrant, error) {
	c, id, agent := q.ConversationId, q.MessageId, q.AgentId
	if a, b := model.ConversationUserIDs(c); a != 0 && !(uid == a && agent == b || uid == b && agent == a) {
		return nil, kxerr.ErrGrantDenied
	}
	for _, who := range []int32{uid, agent} {
		ok, err := s.repo.CanSend(ctx, c, who)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, kxerr.ErrGrantDenied
		}
	}
	m, err := s.repo.visibleMessage(ctx, uid, c, id)
	if err != nil {
		return nil, err
	}
	if m == nil || m.SenderId != uid || m.Body.GetRecalled() != nil {
		return nil, kxerr.ErrGrantDenied
	}
	if len(attachmentIDs(m.Body)) > 0 && !q.IncludeAttachment {
		return nil, kxerr.ErrAttachmentConsent
	}
	// Never copy a resolved preview into a separately authorized event.
	if p := m.GetReplyTo(); p != nil {
		m.ReplyTo = &shared.ReplyContext{MessageId: p.MessageId}
	}
	g, err := grant(s.repo.pg.QueryRow(ctx, `INSERT INTO agent_grants(owner_id,agent_id,conversation_id,message_id,attachment,revision,expires_at)
 SELECT $1,$2,$3,$4,$5,$6,now()+make_interval(secs=>$7)
 WHERE EXISTS (SELECT 1 FROM agent_profiles WHERE user_id=$2 AND status=1)
 AND EXISTS (SELECT 1 FROM users WHERE id=$1 AND NOT retired)
 AND NOT EXISTS(SELECT 1 FROM blocked_users WHERE (user_id=$1 AND blocked_user_id=$2) OR (user_id=$2 AND blocked_user_id=$1))
 AND NOT EXISTS(SELECT 1 FROM sending_restrictions WHERE user_id IN ($1,$2))
 ON CONFLICT(agent_id,conversation_id,message_id) DO UPDATE SET id=EXCLUDED.id,expires_at=EXCLUDED.expires_at,attachment=EXCLUDED.attachment,revision=EXCLUDED.revision
 RETURNING `+grantFields, uid, agent, c, id, q.IncludeAttachment, m.GetUpdatedAt(), float64(q.TtlSeconds)))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, kxerr.ErrGrantDenied
	}
	if err != nil {
		return nil, err
	}
	event := &nats.UpdateEvent{UserId: agent, Update: &shared.SnUpdate{Update: &shared.SnUpdate_MessageEnvelope{MessageEnvelope: m}}}
	if err = s.pub.PublishUpdate(ctx, agent, event); err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_, _ = s.repo.pg.Exec(cleanup, "DELETE FROM agent_grants WHERE id=$1", g.GrantId)
		return nil, err
	}
	return g, nil
}
func (h Safety) RevokeAgentAccess(ctx context.Context, r *connect.Request[api.RevokeAgentAccessRequest]) (*connect.Response[api.RevokeAgentAccessResponse], error) {
	_, err := h.Messages.repo.pg.Exec(ctx, "DELETE FROM agent_grants WHERE id=$1 AND owner_id=$2", r.Msg.GrantId, middleware.MustFromContext(ctx).UserID)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&api.RevokeAgentAccessResponse{}), nil
}
func (h Safety) ListAgentGrants(ctx context.Context, r *connect.Request[api.ListAgentGrantsRequest]) (*connect.Response[api.ListAgentGrantsResponse], error) {
	rows, err := h.Messages.repo.pg.Query(ctx, "SELECT "+grantFields+" FROM agent_grants WHERE owner_id=$1 AND expires_at>now() AND ($2::bigint=0 OR id<$2) ORDER BY id DESC LIMIT 50", middleware.MustFromContext(ctx).UserID, r.Msg.BeforeId)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*api.AgentGrant, error) { return grant(row) })
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&api.ListAgentGrantsResponse{Grants: list}), nil
}

func (r *Repository) checkSending(ctx context.Context, uid int32) error {
	var blocked bool
	if err := r.pg.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM sending_restrictions WHERE user_id=$1) OR EXISTS(SELECT 1 FROM users WHERE id=$1 AND retired)", uid).Scan(&blocked); err != nil {
		return err
	}
	if blocked {
		return kxerr.ErrSendBlocked
	}
	return nil
}

const pruneCases = `DELETE FROM safety_cases WHERE closed_at<now()-interval '30 days'
 AND NOT EXISTS (SELECT 1 FROM sending_restrictions r WHERE r.case_id=safety_cases.id)`

const pruneReceipts = `DELETE FROM deletion_receipts WHERE receipt_hash IN
 (SELECT receipt_hash FROM deletion_progress WHERE expires_at<=now() LIMIT 5000)`

// RunGrantCleanup removes expired metadata. Read checks never depend on the sweep.
func (s *Service) RunGrantCleanup(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		sweep, cancel := context.WithTimeout(ctx, 10*time.Second)
		_, err := s.repo.pg.Exec(sweep, "DELETE FROM agent_grants WHERE id IN (SELECT id FROM agent_grants WHERE expires_at<=now() ORDER BY expires_at LIMIT 5000 FOR UPDATE SKIP LOCKED)")
		if err == nil {
			_, err = s.repo.pg.Exec(sweep, "DELETE FROM agent_tasks WHERE updated_at<now()-interval '30 days'")
		}
		if err == nil {
			_, err = s.repo.pg.Exec(sweep, pruneCases)
		}
		if err == nil {
			_, err = s.repo.pg.Exec(sweep, pruneReceipts)
		}
		if err == nil {
			_, err = s.repo.pg.Exec(sweep, "DELETE FROM safety_actions WHERE created_at<now()-interval '90 days' AND NOT EXISTS(SELECT 1 FROM sending_restrictions r WHERE r.case_id=safety_actions.case_id)")
		}
		cancel()
		if err != nil && ctx.Err() == nil {
			kxlog.Warn("privacy retention cleanup failed")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
