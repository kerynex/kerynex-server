package message

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	api "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	"github.com/kerynex/kerynex-server/internal/middleware"
	"google.golang.org/protobuf/proto"
)

// Tasks serializes decisions and the sandbox effect on the same task row.
type Tasks struct{ Messages *Service }

const (
	taskQueued    = api.TaskState_TASK_STATE_QUEUED
	taskRunning   = api.TaskState_TASK_STATE_RUNNING
	taskPending   = api.TaskState_TASK_STATE_PENDING
	taskApproved  = api.TaskState_TASK_STATE_APPROVED
	taskSucceeded = api.TaskState_TASK_STATE_SUCCEEDED
	taskRejected  = api.TaskState_TASK_STATE_REJECTED
	taskCancelled = api.TaskState_TASK_STATE_CANCELLED
	taskExpired   = api.TaskState_TASK_STATE_EXPIRED
	taskFailed    = api.TaskState_TASK_STATE_FAILED
	taskRevoked   = api.TaskState_TASK_STATE_REVOKED
)

func live(s api.TaskState) bool { return s >= taskQueued && s <= taskApproved }

// The grant lock serializes with revocation, source changes and membership triggers.
// Check both participants again even if a grant row survived a policy change.
const taskGrant = `SELECT g.owner_id,g.agent_id,g.conversation_id,g.message_id,
 floor(extract(epoch from g.expires_at)*1000)::bigint
 FROM agent_grants g JOIN agent_profiles a ON a.user_id=g.agent_id AND a.status=1
 WHERE g.id=$1 AND $2 IN (g.owner_id,g.agent_id)
 AND NOT EXISTS(SELECT 1 FROM blocked_users WHERE (user_id=g.agent_id AND blocked_user_id=g.owner_id) OR (user_id=g.owner_id AND blocked_user_id=g.agent_id))
 AND NOT EXISTS(SELECT 1 FROM sending_restrictions WHERE user_id IN(g.agent_id,g.owner_id))
 AND NOT EXISTS(SELECT 1 FROM users WHERE id IN(g.agent_id,g.owner_id) AND retired)
 AND ((g.conversation_id>2147483647 AND EXISTS(SELECT 1 FROM contacts WHERE user_id=g.owner_id AND contact_user_id=g.agent_id)
 AND EXISTS(SELECT 1 FROM contacts WHERE user_id=g.agent_id AND contact_user_id=g.owner_id))
 OR EXISTS(SELECT 1 FROM groups t JOIN group_members x ON t.id=x.group_id JOIN group_members y ON t.id=y.group_id
 WHERE t.id=g.conversation_id AND t.status=1 AND x.user_id=g.agent_id AND y.user_id=g.owner_id))
 FOR SHARE OF g`

// Use the grant issuer's clock even when requests land on different API hosts.
// Read it after acquiring locks, not at transaction start.
func taskTime(ctx context.Context, tx pgx.Tx) (int64, error) {
	var now int64
	err := tx.QueryRow(ctx, "SELECT floor(extract(epoch FROM clock_timestamp())*1000)::bigint").Scan(&now)
	return now, err
}

func taskPermission(ctx context.Context, tx pgx.Tx, id int64, uid int32) (*api.TaskSnapshot, error) {
	t := &api.TaskSnapshot{TaskId: id, Run: 1, State: taskQueued}
	err := tx.QueryRow(ctx, taskGrant, id, uid).Scan(&t.OwnerId, &t.AgentId, &t.ConversationId, &t.MessageId, &t.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return t, err
}

func appendTask(ctx context.Context, tx pgx.Tx, t *api.TaskSnapshot, actor int32, now int64) error {
	t.Version++
	t.ActorId = actor
	t.UpdatedAt = now
	data, err := proto.Marshal(t)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO task_events(task_id,run,version,snapshot) VALUES($1,$2,$3,$4)`, t.TaskId, t.Run, t.Version, data); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE agent_tasks SET snapshot=$2,active=$3,updated_at=clock_timestamp() WHERE id=$1`, t.TaskId, data, live(t.State))
	return err
}

func (h Tasks) CreateTask(ctx context.Context, r *connect.Request[api.CreateTaskRequest]) (*connect.Response[api.CreateTaskResponse], error) {
	uid := middleware.MustFromContext(ctx).UserID
	var result api.CreateTaskResponse
	err := pgx.BeginFunc(ctx, h.Messages.repo.pg, func(tx pgx.Tx) error {
		// Account retirement holds the user row before removing grants and tasks.
		var owner int32
		err := tx.QueryRow(ctx, "SELECT id FROM users WHERE id=$1 AND NOT retired FOR KEY SHARE", uid).Scan(&owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return kxerr.ErrGrantDenied
		}
		if err != nil {
			return err
		}
		t, err := taskPermission(ctx, tx, r.Msg.GrantId, uid)
		if err != nil {
			return err
		}
		result.Task, err = ensureTask(ctx, tx, uid, t)
		return err
	})
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&result), nil
}

func ensureTask(ctx context.Context, tx pgx.Tx, uid int32, t *api.TaskSnapshot) (*api.TaskSnapshot, error) {
	now, err := taskTime(ctx, tx)
	if err != nil {
		return nil, err
	}
	if t == nil || t.OwnerId != uid || t.ExpiresAt <= now {
		return nil, kxerr.ErrGrantDenied
	}
	tag, err := tx.Exec(ctx, `INSERT INTO agent_tasks(id,owner_id,agent_id,conversation_id) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`, t.TaskId, uid, t.AgentId, t.ConversationId)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return loadTask(ctx, tx, t.TaskId, uid)
	}
	return t, appendTask(ctx, tx, t, uid, now)
}

func readSnapshot(row pgx.Row) (*api.TaskSnapshot, error) {
	var data []byte
	if err := row.Scan(&data); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, kxerr.ErrGrantDenied
		}
		return nil, err
	}
	t := new(api.TaskSnapshot)
	return t, proto.Unmarshal(data, t)
}

// Reconcile expiry on every read and command, without depending on a timer.
func loadTask(ctx context.Context, tx pgx.Tx, id int64, uid int32) (*api.TaskSnapshot, error) {
	t, err := readSnapshot(tx.QueryRow(ctx, "SELECT snapshot FROM agent_tasks WHERE id=$1 AND $2 IN(owner_id,agent_id) FOR UPDATE", id, uid))
	if err != nil {
		return nil, err
	}
	if !live(t.State) && uid == t.OwnerId {
		return t, nil
	}
	g, err := taskPermission(ctx, tx, id, uid)
	if err != nil {
		return nil, err
	}
	now, err := taskTime(ctx, tx)
	if err != nil {
		return nil, err
	}
	if uid == t.AgentId && (g == nil || g.ExpiresAt <= now) {
		return nil, kxerr.ErrGrantDenied
	}
	if live(t.State) {
		switch {
		case now >= t.ExpiresAt:
			t.State = taskExpired
		case g == nil:
			t.State = taskRevoked
		default:
			return t, nil
		}
		err = appendTask(ctx, tx, t, 0, now)
	}
	return t, err
}

func (h Tasks) GetTask(ctx context.Context, r *connect.Request[api.GetTaskRequest]) (*connect.Response[api.GetTaskResponse], error) {
	uid := middleware.MustFromContext(ctx).UserID
	q := r.Msg
	var out api.GetTaskResponse
	err := pgx.BeginFunc(ctx, h.Messages.repo.pg, func(tx pgx.Tx) error {
		t, err := loadTask(ctx, tx, q.TaskId, uid)
		if err != nil {
			return err
		}
		if q.Run != 0 && q.Run != t.Run {
			t, err = readSnapshot(tx.QueryRow(ctx, "SELECT snapshot FROM task_events WHERE task_id=$1 AND run=$2 ORDER BY version DESC LIMIT 1", q.TaskId, q.Run))
			if err != nil {
				return err
			}
		}
		out.Task = t
		rows, err := tx.Query(ctx, `SELECT snapshot FROM task_events WHERE task_id=$1 AND ($2::int=0 OR run=$2) AND version>$3 ORDER BY version LIMIT 51`, q.TaskId, q.Run, q.AfterVersion)
		if err != nil {
			return err
		}
		out.Events, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (*api.TaskSnapshot, error) { return readSnapshot(row) })
		if len(out.Events) > 50 {
			out.HasMore = true
			out.Events = out.Events[:50]
		}
		return err
	})
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&out), nil
}

func (h Tasks) ListTasks(ctx context.Context, r *connect.Request[api.ListTasksRequest]) (*connect.Response[api.ListTasksResponse], error) {
	uid := middleware.MustFromContext(ctx).UserID
	q := r.Msg
	var out api.ListTasksResponse
	err := pgx.BeginFunc(ctx, h.Messages.repo.pg, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, CASE WHEN NOT active AND owner_id=$1 THEN snapshot END FROM agent_tasks t WHERE (owner_id=$1 OR (agent_id=$1 AND EXISTS(SELECT 1 FROM agent_grants WHERE id=t.id AND expires_at>now())))
 AND ($2::bigint=0 OR id<$2) AND ($3::bigint=0 OR conversation_id=$3) AND (NOT $4 OR active)
 ORDER BY id DESC LIMIT 51`, uid, q.BeforeId, q.ConversationId, q.ActiveOnly)
		if err != nil {
			return err
		}
		// Owner history is already final. Avoid locking and reading each row again.
		type listed struct {
			ID       int64
			Snapshot []byte
		}
		ids, err := pgx.CollectRows(rows, pgx.RowToStructByPos[listed])
		if err != nil {
			return err
		}
		if len(ids) > 50 {
			out.NextBeforeId = ids[49].ID
			ids = ids[:50]
		}
		for _, row := range ids {
			if row.Snapshot != nil {
				t := new(api.TaskSnapshot)
				if err := proto.Unmarshal(row.Snapshot, t); err != nil {
					return err
				}
				out.Tasks = append(out.Tasks, t)
				continue
			}
			t, err := loadTask(ctx, tx, row.ID, uid)
			if errors.Is(err, kxerr.ErrGrantDenied) {
				continue
			}
			if err != nil {
				return err
			}
			if !q.ActiveOnly || live(t.State) {
				out.Tasks = append(out.Tasks, t)
			}
		}
		return nil
	})
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&out), nil
}

func (h Tasks) UpdateTask(ctx context.Context, r *connect.Request[api.UpdateTaskRequest]) (*connect.Response[api.UpdateTaskResponse], error) {
	uid := middleware.MustFromContext(ctx).UserID
	q := r.Msg
	var out api.UpdateTaskResponse
	err := pgx.BeginFunc(ctx, h.Messages.repo.pg, func(tx pgx.Tx) error {
		t, err := loadTask(ctx, tx, q.TaskId, uid)
		if err != nil {
			return err
		}
		out.Task = t
		switch q.Action {
		case api.TaskAction_TASK_ACTION_CANCEL, api.TaskAction_TASK_ACTION_RETRY, api.TaskAction_TASK_ACTION_APPROVE, api.TaskAction_TASK_ACTION_REJECT:
			if uid != t.OwnerId {
				return kxerr.ErrGrantDenied
			}
		default:
			if uid != t.AgentId {
				return kxerr.ErrGrantDenied
			}
		}
		if t.Run != q.Run || t.Version != q.Version {
			return nil
		}
		if q.Action == api.TaskAction_TASK_ACTION_RETRY && t.State != taskFailed {
			return nil
		}
		if !live(t.State) && q.Action != api.TaskAction_TASK_ACTION_RETRY {
			return nil
		}
		if exceedsDraftLimit(t, q.Action) {
			return kxerr.ErrSafetyLimit
		}
		g, err := taskPermission(ctx, tx, t.TaskId, uid)
		if err != nil {
			return err
		}
		now, err := taskTime(ctx, tx)
		if err != nil {
			return err
		}
		if g == nil || now >= g.ExpiresAt {
			return kxerr.ErrGrantDenied
		}
		if live(t.State) && now >= t.ExpiresAt {
			t.State = taskExpired
			return appendTask(ctx, tx, t, 0, now)
		}
		if !transition(t, q, g.ExpiresAt, now) {
			return nil
		}
		if t.State == taskSucceeded {
			// The sandbox is transactional. An ambiguous client response is reconciled
			// by reading the snapshot, never by invoking a second publishing tool.
			t.ResultId = fmt.Sprintf("sandbox-%d-%d", t.TaskId, t.Run)
			tag, err := tx.Exec(ctx, `INSERT INTO sandbox_posts(task_id,run,result_id,target,content)
 SELECT $1,$2,$3,$4,$5 WHERE extract(epoch FROM clock_timestamp())*1000 < $6::bigint`, t.TaskId, t.Run, t.ResultId, t.Proposal.Target, t.Proposal.Content, t.ExpiresAt)
			if err == nil && tag.RowsAffected() == 0 {
				t.State = taskExpired
				t.ResultId = ""
				return appendTask(ctx, tx, t, 0, t.ExpiresAt)
			}
			if err != nil {
				return err
			}
		}
		out.Applied = true
		return appendTask(ctx, tx, t, uid, now)
	})
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&out), nil
}

// Reserve versions for retry, start and the first draft before opening a new run.
// Decisions, delivery and cancellation remain possible after the last draft.
func exceedsDraftLimit(t *api.TaskSnapshot, action api.TaskAction) bool {
	const lastDraft = 256
	switch action {
	case api.TaskAction_TASK_ACTION_RETRY:
		return t.State == taskFailed && t.Version > lastDraft-3
	case api.TaskAction_TASK_ACTION_PROPOSE:
		return (t.State == taskRunning || t.State == taskPending || t.State == taskApproved) && t.Version >= lastDraft
	default:
		return false
	}
}

func transition(t *api.TaskSnapshot, q *api.UpdateTaskRequest, deadline, now int64) bool {
	switch q.Action {
	case api.TaskAction_TASK_ACTION_START:
		if t.State != taskQueued {
			return false
		}
		t.State = taskRunning
	case api.TaskAction_TASK_ACTION_PROPOSE:
		if t.State != taskRunning && t.State != taskPending && t.State != taskApproved {
			return false
		}
		t.State = taskPending
		t.Proposal = q.Proposal
		t.ExpiresAt = min(deadline, now+int64(q.Proposal.TtlSeconds)*1000)
	case api.TaskAction_TASK_ACTION_APPROVE, api.TaskAction_TASK_ACTION_REJECT:
		if t.State != taskPending {
			return false
		}
		t.State = taskApproved
		if q.Action == api.TaskAction_TASK_ACTION_REJECT {
			t.State = taskRejected
		}
	case api.TaskAction_TASK_ACTION_PUBLISH:
		if t.State != taskApproved {
			return false
		}
		t.State = taskSucceeded
	case api.TaskAction_TASK_ACTION_CANCEL:
		t.State = taskCancelled
	case api.TaskAction_TASK_ACTION_FAIL:
		t.State = taskFailed
		t.Failure = q.Failure
	case api.TaskAction_TASK_ACTION_RETRY:
		t.State = taskQueued
		t.Run++
		t.Proposal = nil
		t.ExpiresAt = deadline
		t.Failure = ""
	default:
		return false
	}
	return true
}
