package message

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	api "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	"github.com/kerynex/kerynex-server/internal/middleware"
)

func (h Workspace) ListFollowUps(ctx context.Context, r *connect.Request[api.ListFollowUpsRequest]) (*connect.Response[api.ListFollowUpsResponse], error) {
	uid, q := middleware.MustFromContext(ctx).UserID, r.Msg
	rows, err := h.Messages.repo.pg.Query(ctx, `SELECT f.id,f.conversation_id,f.message_id,f.version,f.due_at,f.completed,coalesce(f.task_id,0),f.notified AND NOT c.is_muted,
 coalesce(p.message_id,0),coalesce(p.message_id=0,false)
 FROM follow_ups f JOIN user_conversations c USING(user_id,conversation_id)
 LEFT JOIN follow_up_posts p ON p.task_id=f.task_id
 WHERE f.user_id=$1 AND NOT c.is_deleted AND f.message_id>c.max_deleted_message_id
 AND ($2::bigint=0 OR f.conversation_id=$2) AND ($3::bigint=0 OR f.id<$3)
 AND CASE $4::text
 WHEN 'open' THEN NOT f.completed
 WHEN 'completed' THEN f.completed
 WHEN 'due' THEN NOT f.completed AND f.due_at>0 AND f.due_at<=floor(extract(epoch from statement_timestamp())*1000)::bigint
 WHEN 'inbox' THEN f.notified AND NOT c.is_muted AND NOT f.completed
 ELSE true END ORDER BY f.id DESC LIMIT 26`, uid, q.ConversationId, q.BeforeId, q.View)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	type item struct {
		ID, Chat, Message, Version, Due int64
		Completed                       bool
		Task                            int64
		Notified                        bool
		Published                       int64
		Pending                         bool
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[item])
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	out := new(api.ListFollowUpsResponse)
	if len(items) > 25 {
		out.NextBeforeId = items[24].ID
		items = items[:25]
	}
	for _, i := range items {
		m, e := h.Messages.GetMessage(ctx, uid, i.Chat, i.Message)
		if errors.Is(e, kxerr.ErrMessageNotFound) || errors.Is(e, kxerr.ErrNotConversationMember) {
			continue
		}
		if e != nil {
			return nil, kxerr.ToConnect(e)
		}
		src := sourceHit(&api.FindSourcesRequest{View: "later"}, m, 0, uid)
		if src != nil {
			out.Items = append(out.Items, &api.FollowUp{Id: i.ID, Version: i.Version, DueAt: i.Due, Completed: i.Completed, TaskId: i.Task, Notified: i.Notified, PublishedMessageId: i.Published, PublicationPending: i.Pending, Source: src})
		}
	}
	return connect.NewResponse(out), nil
}

func (h Workspace) ChangeFollowUp(ctx context.Context, r *connect.Request[api.ChangeFollowUpRequest]) (*connect.Response[api.ChangeFollowUpResponse], error) {
	uid, q := middleware.MustFromContext(ctx).UserID, r.Msg
	if q.Action != "delete" {
		m, err := h.Messages.GetMessage(ctx, uid, q.ConversationId, q.MessageId)
		if err != nil {
			return nil, kxerr.ToConnect(err)
		}
		if m.Body.GetRecalled() != nil {
			return nil, kxerr.ToConnect(kxerr.ErrMessageNotFound)
		}
	}
	out := new(api.ChangeFollowUpResponse)
	err := pgx.BeginFunc(ctx, h.Messages.repo.pg, func(tx pgx.Tx) error {
		// Lock the owner first to serialize retries and avoid racing account erasure.
		var owner int32
		if err := tx.QueryRow(ctx, "SELECT id FROM users WHERE id=$1 AND NOT retired FOR UPDATE", uid).Scan(&owner); err != nil {
			return err
		}
		// A UUID identifies one operation. Reusing it with different inputs
		// must never report success for an unrelated mutation.
		fingerprint := sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%d/%s/%d/%d", q.ConversationId, q.MessageId, q.Version, q.Action, q.DueAt, q.GrantId)))
		err := tx.QueryRow(ctx, "SELECT version, request_hash <> $3 FROM follow_up_receipts WHERE user_id=$1 AND request_id=$2::text::uuid", uid, q.RequestId, fingerprint[:]).Scan(&out.Version, &out.Conflict)
		if out.Conflict {
			out.Version = 0
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		version, err := changeFollowUp(ctx, tx, uid, q)
		if errors.Is(err, pgx.ErrNoRows) {
			out.Conflict = true
			return nil
		}
		if err != nil {
			return err
		}
		out.Version = version
		_, err = tx.Exec(ctx, "INSERT INTO follow_up_receipts(user_id,request_id,version,request_hash) VALUES($1,$2::text::uuid,$3,$4)", uid, q.RequestId, version, fingerprint[:])
		return err
	})
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(out), nil
}

func changeFollowUp(ctx context.Context, tx pgx.Tx, uid int32, q *api.ChangeFollowUpRequest) (int64, error) {
	var version int64
	args := []any{uid, q.ConversationId, q.MessageId, q.Version}
	const key = " WHERE user_id=$1 AND conversation_id=$2 AND message_id=$3 AND version=$4"
	const bump = "UPDATE follow_ups SET version=nextval('follow_up_versions'),"
	var stmt string
	switch q.Action {
	case "create":
		args[3] = q.DueAt
		stmt = "INSERT INTO follow_ups(user_id,conversation_id,message_id,due_at) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING"
	case "delete":
		stmt = "DELETE FROM follow_ups" + key
	case "reschedule", "complete", "reopen":
		args = append(args, q.DueAt, q.Action == "complete", q.Action == "reopen")
		stmt = bump + " notified=false,due_at=$5,completed=$6" + key + " AND completed=$7"
	case "delegate":
		grant, err := taskPermission(ctx, tx, q.GrantId, uid)
		if err != nil {
			return 0, err
		}
		if grant == nil || grant.OwnerId != uid || grant.ConversationId != q.ConversationId || grant.MessageId != q.MessageId {
			return 0, kxerr.ErrGrantDenied
		}
		// Claim the expected version before creating the task, in this same transaction.
		err = tx.QueryRow(ctx, "SELECT version FROM follow_ups"+key+" AND NOT completed AND task_id IS NULL FOR UPDATE", args...).Scan(&version)
		if err != nil {
			return 0, err
		}
		if _, err = ensureTask(ctx, tx, uid, grant); err != nil {
			return 0, err
		}
		stmt = bump + " task_id=$5" + key
		args = append(args, q.GrantId)
	default:
		return 0, kxerr.ErrGrantDenied
	}
	err := tx.QueryRow(ctx, stmt+" RETURNING version", args...).Scan(&version)
	return version, err
}
