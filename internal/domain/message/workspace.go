package message

import (
	"context"
	"errors"
	"sort"
	"strings"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	api "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	shared "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/middleware"
)

// Workspace uses the same history filters as point reads. No secondary copy of message text.
type Workspace struct{ Messages *Service }

func mentioned(m *shared.MessageEnvelope, uid int32) bool {
	entities := m.Body.GetText().GetEntities()
	if m.Body.GetMarkdown() != nil {
		entities = m.Body.GetMarkdown().Entities
	}
	for _, e := range entities {
		if a := e.GetMention(); a != nil && e.Type == shared.MessageEntityType_MESSAGE_ENTITY_TYPE_MENTION && (a.UserId == uid || a.IsAll) {
			return true
		}
	}
	return false
}

func keywordHit(text, keywords string) bool {
	text = strings.ToLower(text)
	for _, k := range strings.FieldsFunc(keywords, func(r rune) bool { return r == ',' || r == '，' || r == '\n' }) {
		if k = strings.TrimSpace(k); k != "" && strings.Contains(text, strings.ToLower(k)) {
			return true
		}
	}
	return false
}

func sourceHit(q *api.FindSourcesRequest, m *shared.MessageEnvelope, read int64, uid int32) *api.SourceHit {
	if m == nil || m.Body == nil || m.Body.GetRecalled() != nil || m.CreatedAt < q.FromAt || q.UntilAt > 0 && m.CreatedAt >= q.UntilAt {
		return nil
	}
	if q.FilesOnly && m.Body.GetFile() == nil {
		return nil
	}
	if q.View == "mentions" && (m.SenderId == uid || !mentioned(m, uid)) {
		return nil
	}
	if q.SenderId != 0 && m.SenderId != q.SenderId || q.UnreadOnly && (m.MessageId <= read || m.SenderId == uid) {
		return nil
	}
	root := m.GetThreadRootId()
	if root == 0 {
		root = m.MessageId
	}
	if q.ThreadRootId > 0 && root != q.ThreadRootId {
		return nil
	}
	file := m.Body.GetFile()
	text := file.GetFilename()
	if file == nil && !q.FilesOnly {
		text = m.Body.GetText().GetText()
		if text == "" {
			text = m.Body.GetMarkdown().GetRawMarkdown()
		}
	}
	kind := ""
	switch {
	case file != nil:
		kind = "file"
	case m.Body.GetImage() != nil:
		kind = "image"
	case m.Body.GetVideo() != nil:
		kind = "video"
	case m.Body.GetAudio() != nil:
		kind = "audio"
	}
	switch q.View {
	case "media":
		if kind == "" {
			return nil
		}
	case "image", "audio", "video", "file":
		if q.View != kind {
			return nil
		}
	}
	if text == "" && kind != "" && !q.FilesOnly {
		text = "[" + kind + "]"
	}
	if !q.FilesOnly && text == "" && (q.View == "saved" || q.View == "later" || q.View == "pin" || q.View == "threads") {
		text = m.Body.Type.String()
	}
	body := []rune(strings.Join(strings.Fields(text), " "))
	if len(body) == 0 {
		return nil
	}
	lower := strings.ToLower(string(body))
	offset := strings.Index(lower, strings.ToLower(strings.TrimSpace(q.Query)))
	if offset < 0 {
		return nil
	}
	start := max(0, len([]rune(lower[:offset]))-32)
	end := min(len(body), start+180)
	excerpt := string(body[start:end])
	if start > 0 {
		excerpt = "…" + excerpt
	}
	if end < len(body) {
		excerpt += "…"
	}
	return &api.SourceHit{ConversationId: m.ConversationId, MessageId: m.MessageId, SenderId: m.SenderId, ThreadRootId: root, File: file != nil, Excerpt: excerpt, CreatedAt: m.CreatedAt, MessageType: int32(m.Body.Type)}
}

func (h Workspace) FindSources(ctx context.Context, r *connect.Request[api.FindSourcesRequest]) (*connect.Response[api.FindSourcesResponse], error) {
	uid := middleware.MustFromContext(ctx).UserID
	q := r.Msg
	repo := h.Messages.repo
	if q.View == "saved" || q.View == "later" || q.View == "pin" {
		return h.marks(ctx, uid, q)
	}
	var keywords string
	if q.View == "inbox" {
		if err := repo.pg.QueryRow(ctx, "SELECT inbox_keywords FROM users WHERE id=$1", uid).Scan(&keywords); err != nil {
			return nil, kxerr.ToConnect(err)
		}
	}
	rows, err := repo.pg.Query(ctx, `SELECT u.conversation_id,u.last_read_message_id FROM user_conversations u JOIN conversations c ON c.id=u.conversation_id
 WHERE u.user_id=$1 AND NOT u.is_deleted AND (NOT $4 OR NOT u.is_muted) AND ($2::bigint=0 OR u.conversation_id=$2)
 AND (NOT $3 OR c.last_message_id>u.last_read_message_id)
 ORDER BY c.last_message_time DESC,c.id DESC LIMIT 13`, uid, q.ConversationId, q.UnreadOnly, q.View == "inbox")
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	type scope struct{ Chat, Read int64 }
	chats, err := pgx.CollectRows(rows, pgx.RowToStructByPos[scope])
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	out := &api.FindSourcesResponse{Truncated: len(chats) > 12}
	for _, ch := range chats[:min(12, len(chats))] {
		ok, err := repo.CanRead(ctx, ch.Chat, uid)
		if err != nil {
			return nil, kxerr.ToConnect(err)
		}
		if !ok {
			continue
		}
		var before *int64
		if q.BeforeId > 0 {
			before = &q.BeforeId
		}
		msgs, err := repo.GetMessageHistory(ctx, uid, ch.Chat, before, nil, 100)
		if err != nil {
			return nil, kxerr.ToConnect(err)
		}
		if len(msgs) > 100 {
			out.Truncated = true
			msgs = msgs[:100]
			if q.ConversationId > 0 {
				out.NextBeforeId = msgs[99].MessageId
			}
		}
		joined := make(map[int64]bool)
		if q.View == "threads" {
			for _, m := range msgs {
				if m.SenderId == uid && m.Body.GetRecalled() == nil {
					id := m.GetThreadRootId()
					if id == 0 {
						id = m.MessageId
					}
					joined[id] = true
				}
			}
		}
		for _, m := range msgs {
			if q.View == "threads" && (!joined[m.GetThreadRootId()] || m.GetThreadRootId() == 0) {
				continue
			}
			if q.View == "inbox" && (m.SenderId == uid || !(m.MessageId > ch.Read || mentioned(m, uid) || keywordHit(m.Body.GetText().GetText()+m.Body.GetMarkdown().GetRawMarkdown()+m.Body.GetFile().GetFilename(), keywords))) {
				continue
			}
			if hit := sourceHit(q, m, ch.Read, uid); hit != nil {
				if q.ConversationId > 0 && len(out.Hits) == 50 {
					out.Truncated = true
					out.NextBeforeId = out.Hits[49].MessageId
					return connect.NewResponse(out), nil
				}
				out.Hits = append(out.Hits, hit)
				delete(joined, hit.ThreadRootId)
			}
		}
	}
	sort.SliceStable(out.Hits, func(i, j int) bool { return out.Hits[i].CreatedAt > out.Hits[j].CreatedAt })
	if len(out.Hits) > 50 {
		out.Truncated = true
		out.Hits = out.Hits[:50]
	}
	return connect.NewResponse(out), nil
}

// Marks never cache a body. Rehydrate through the caller's current visibility filter.
func (h Workspace) marks(ctx context.Context, uid int32, q *api.FindSourcesRequest) (*connect.Response[api.FindSourcesResponse], error) {
	repo := h.Messages.repo
	rows, err := repo.pg.Query(ctx, `SELECT m.conversation_id,m.message_id,u.last_read_message_id FROM message_marks m JOIN user_conversations u USING(user_id,conversation_id)
 WHERE m.user_id=$1 AND m.kind=$2 AND NOT u.is_deleted AND ($3::bigint=0 OR m.conversation_id=$3) AND ($4::bigint=0 OR m.message_id<$4)
 ORDER BY CASE WHEN $3=0 THEN m.created_at END DESC,m.message_id DESC LIMIT 51`, uid, q.View, q.ConversationId, q.BeforeId)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	type mark struct{ Chat, ID, Read int64 }
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[mark])
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	out := &api.FindSourcesResponse{Truncated: len(items) > 50}
	if out.Truncated && q.ConversationId != 0 {
		out.NextBeforeId = items[49].ID
	}
	for _, item := range items[:min(len(items), 50)] {
		m, e := h.Messages.GetMessage(ctx, uid, item.Chat, item.ID)
		if errors.Is(e, kxerr.ErrMessageNotFound) || errors.Is(e, kxerr.ErrNotConversationMember) {
			continue
		}
		if e != nil {
			return nil, kxerr.ToConnect(e)
		}
		if hit := sourceHit(q, m, item.Read, uid); hit != nil {
			out.Hits = append(out.Hits, hit)
		}
	}
	return connect.NewResponse(out), nil
}

// Return one contiguous replacement. Never split a UTF-8 code point.
func replacement(oldText, newText string) (string, string) {
	a, b := []rune(oldText), []rune(newText)
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	return string(a), string(b)
}

func (h Workspace) ListRevisions(ctx context.Context, r *connect.Request[api.ListRevisionsRequest]) (*connect.Response[api.ListRevisionsResponse], error) {
	uid := middleware.MustFromContext(ctx).UserID
	repo := h.Messages.repo
	t, err := readSnapshot(repo.pg.QueryRow(ctx, "SELECT snapshot FROM agent_tasks WHERE id=$1 AND owner_id=$2", r.Msg.TaskId, uid))
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	m, err := h.Messages.GetMessage(ctx, uid, t.ConversationId, t.MessageId)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	if m.SenderId != uid || m.Body.GetRecalled() != nil {
		return nil, kxerr.ToConnect(kxerr.ErrGrantDenied)
	}
	rows, err := repo.pg.Query(ctx, "SELECT snapshot FROM task_events WHERE task_id=$1 ORDER BY version", t.TaskId)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	defer rows.Close()
	out := &api.ListRevisionsResponse{ConversationId: t.ConversationId, MessageId: t.MessageId, AgentId: t.AgentId}
	var previous string
	for rows.Next() {
		snap, err := readSnapshot(rows)
		if err != nil {
			return nil, kxerr.ToConnect(err)
		}
		if snap.State != taskPending {
			continue
		}
		content := snap.Proposal.GetContent()
		removed, added := replacement(previous, content)
		out.Revisions = append(out.Revisions, &api.DraftRevision{Run: snap.Run, Version: snap.Version, Content: content, Removed: removed, Added: added})
		previous = content
	}
	if rows.Err() != nil {
		return nil, kxerr.ToConnect(rows.Err())
	}
	return connect.NewResponse(out), nil
}

func (h Workspace) ListMemories(ctx context.Context, _ *connect.Request[api.ListMemoriesRequest]) (*connect.Response[api.ListMemoriesResponse], error) {
	uid := middleware.MustFromContext(ctx).UserID
	rows, err := h.Messages.repo.pg.Query(ctx, "SELECT conversation_id,agent_id,version,preference FROM scoped_memories WHERE owner_id=$1 ORDER BY version DESC", uid)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	memories, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*api.ScopedMemory, error) {
		m := new(api.ScopedMemory)
		return m, row.Scan(&m.ConversationId, &m.AgentId, &m.Version, &m.Text)
	})
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&api.ListMemoriesResponse{Memories: memories}), nil
}

func (h Workspace) SetMemory(ctx context.Context, r *connect.Request[api.SetMemoryRequest]) (*connect.Response[api.SetMemoryResponse], error) {
	uid := middleware.MustFromContext(ctx).UserID
	q := r.Msg
	out := new(api.SetMemoryResponse)
	err := pgx.BeginFunc(ctx, h.Messages.repo.pg, func(tx pgx.Tx) error {
		var owner int32
		if err := tx.QueryRow(ctx, "SELECT id FROM users WHERE id=$1 AND NOT retired FOR UPDATE", uid).Scan(&owner); err != nil {
			return err
		}
		// Erasure always works, even after leaving the conversation.
		if q.Text == "" {
			tag, err := tx.Exec(ctx, "DELETE FROM scoped_memories WHERE owner_id=$1 AND conversation_id=$2 AND agent_id=$3 AND version=$4", uid, q.ConversationId, q.AgentId, q.Version)
			out.Applied = tag.RowsAffected() == 1
			return err
		}
		var id int64
		err := tx.QueryRow(ctx, `SELECT id FROM agent_grants WHERE owner_id=$1 AND conversation_id=$2 AND agent_id=$3 AND expires_at>clock_timestamp() ORDER BY id DESC LIMIT 1`, uid, q.ConversationId, q.AgentId).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return kxerr.ErrGrantDenied
		}
		if err != nil {
			return err
		}
		grant, err := taskPermission(ctx, tx, id, uid)
		if err != nil {
			return err
		}
		if grant == nil {
			return kxerr.ErrGrantDenied
		}
		if q.Version == 0 {
			var count int
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM scoped_memories WHERE owner_id=$1", uid).Scan(&count); err != nil {
				return err
			}
			if count >= 64 {
				return kxerr.ErrSafetyLimit
			}
			tag, err := tx.Exec(ctx, `INSERT INTO scoped_memories(owner_id,conversation_id,agent_id,preference) VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`, uid, q.ConversationId, q.AgentId, q.Text)
			out.Applied = tag.RowsAffected() == 1
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE scoped_memories SET preference=$5,version=DEFAULT WHERE owner_id=$1 AND conversation_id=$2 AND agent_id=$3 AND version=$4`, uid, q.ConversationId, q.AgentId, q.Version, q.Text)
		out.Applied = tag.RowsAffected() == 1
		return err
	})
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(out), nil
}

func (h Workspace) ReadTaskMemory(ctx context.Context, r *connect.Request[api.ReadTaskMemoryRequest]) (*connect.Response[api.ReadTaskMemoryResponse], error) {
	uid := middleware.MustFromContext(ctx).UserID
	out := new(api.ReadTaskMemoryResponse)
	err := pgx.BeginFunc(ctx, h.Messages.repo.pg, func(tx pgx.Tx) error {
		t, err := loadTask(ctx, tx, r.Msg.TaskId, uid)
		if err != nil {
			return err
		}
		if t.AgentId != uid || !live(t.State) {
			return kxerr.ErrGrantDenied
		}
		err = tx.QueryRow(ctx, `SELECT preference FROM scoped_memories WHERE owner_id=$1 AND conversation_id=$2 AND agent_id=$3`, t.OwnerId, t.ConversationId, uid).Scan(&out.Text)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(out), nil
}
