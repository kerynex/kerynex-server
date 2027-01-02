package message

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	api "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	shared "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/middleware"
	"github.com/kerynex/kerynex-server/internal/model"
	"github.com/kerynex/kerynex-server/internal/session"
)

// Do not carry mentions, agent controls, reply pointers or file access into another chat.
func forwardText(m *shared.MessageEnvelope) (string, error) {
	text := m.Body.GetText().GetText()
	if text == "" {
		text = m.Body.GetMarkdown().GetRawMarkdown()
	}
	if text == "" {
		return "", kxerr.ErrInvalidMessageType
	}
	if utf8.RuneCountInString(text) > 10000 {
		return "", kxerr.ErrMessageTooLong
	}
	return text, nil
}

func (h Workspace) ForwardMessages(ctx context.Context, r *connect.Request[api.ForwardMessagesRequest]) (*connect.Response[api.ForwardMessagesResponse], error) {
	q := r.Msg
	uid := middleware.MustFromContext(ctx).UserID
	ids := slices.Clone(q.MessageIds)
	slices.Sort(ids)
	texts := make([]string, 0, len(ids))
	for _, id := range ids {
		m, err := h.Messages.GetMessage(ctx, uid, q.ConversationId, id)
		if err != nil {
			return nil, kxerr.ToConnect(err)
		}
		text, err := forwardText(m)
		if err != nil {
			return nil, kxerr.ToConnect(err)
		}
		if q.Merge {
			text = fmt.Sprintf("#%d · %s", m.SenderId, text)
		}
		texts = append(texts, text)
	}
	if q.Merge {
		merged := strings.Join(texts, "\n\n")
		if utf8.RuneCountInString(merged) > 10000 {
			return nil, kxerr.ToConnect(kxerr.ErrMessageTooLong)
		}
		texts = []string{merged}
	}
	out := new(api.ForwardMessagesResponse)
	for i, t := range texts {
		b := &shared.MessageBody{Type: shared.MessageType_MESSAGE_TYPE_TEXT, Content: &shared.MessageBody_Text{Text: &shared.TextContent{Text: t}}}
		sent, err := h.Messages.SendMessage(ctx, uid, &SendMessageParams{ConversationID: q.DestinationId, ClientMessageID: q.BatchId + int64(i), Body: b})
		if err != nil {
			return nil, kxerr.ToConnect(err)
		}
		out.MessageIds = append(out.MessageIds, sent.MessageId)
	}
	return connect.NewResponse(out), nil
}

func (h Workspace) SetMessageMark(ctx context.Context, r *connect.Request[api.SetMessageMarkRequest]) (*connect.Response[api.SetMessageMarkResponse], error) {
	uid, q := middleware.MustFromContext(ctx).UserID, r.Msg
	sql := "DELETE FROM message_marks WHERE user_id=$1 AND kind=$2 AND conversation_id=$3 AND message_id=$4"
	if q.Enabled {
		m, err := h.Messages.GetMessage(ctx, uid, q.ConversationId, q.MessageId)
		if err != nil {
			return nil, kxerr.ToConnect(err)
		}
		if m.Body.GetRecalled() != nil {
			return nil, kxerr.ToConnect(kxerr.ErrMessageNotFound)
		}
		sql = "INSERT INTO message_marks(user_id,kind,conversation_id,message_id) SELECT id,$2,$3,$4 FROM users WHERE id=$1 AND NOT retired ON CONFLICT DO NOTHING"
	}
	if _, err := h.Messages.repo.pg.Exec(ctx, sql, uid, q.Kind, q.ConversationId, q.MessageId); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(&api.SetMessageMarkResponse{}), nil
}

// A cleared draft is a versioned tombstone. A late device cannot resurrect it.
func (h Workspace) ChatState(ctx context.Context, r *connect.Request[api.ChatStateRequest]) (*connect.Response[api.ChatStateResponse], error) {
	uid, q := middleware.MustFromContext(ctx).UserID, r.Msg
	repo := h.Messages.repo
	ok, err := repo.CanRead(ctx, q.ConversationId, uid)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	if !ok {
		return nil, kxerr.ToConnect(kxerr.ErrNotConversationMember)
	}
	if q.ThreadRootId != 0 {
		m, e := h.Messages.GetMessage(ctx, uid, q.ConversationId, q.ThreadRootId)
		if e != nil || m.GetThreadRootId() != 0 && m.GetThreadRootId() != q.ThreadRootId {
			return nil, kxerr.ToConnect(kxerr.ErrMessageNotFound)
		}
	}
	if q.Draft != nil && q.AnchorId != 0 {
		m, e := h.Messages.GetMessage(ctx, uid, q.ConversationId, q.AnchorId)
		if e != nil || m.GetBody().GetRecalled() != nil || (q.ThreadRootId != 0 && q.AnchorId != q.ThreadRootId && m.GetThreadRootId() != q.ThreadRootId) {
			return nil, kxerr.ToConnect(kxerr.ErrMessageNotFound)
		}
	}
	out := new(api.ChatStateResponse)
	err = pgx.BeginFunc(ctx, repo.pg, func(tx pgx.Tx) error {
		var owner int32
		if q.Draft != nil {
			if err := tx.QueryRow(ctx, "SELECT id FROM users WHERE id=$1 AND NOT retired FOR UPDATE", uid).Scan(&owner); err != nil {
				return err
			}
		}
		err := tx.QueryRow(ctx, "SELECT draft,anchor_id,version FROM chat_states WHERE user_id=$1 AND conversation_id=$2 AND thread_root_id=$3", uid, q.ConversationId, q.ThreadRootId).Scan(&out.Draft, &out.AnchorId, &out.Version)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if q.Draft == nil {
			return nil
		}
		if out.Version != q.Version {
			out.Conflict = true
			return nil
		}
		out.Draft, out.AnchorId, out.Version = *q.Draft, q.AnchorId, out.Version+1
		_, err = tx.Exec(ctx, `INSERT INTO chat_states(user_id,conversation_id,thread_root_id,draft,anchor_id,version) VALUES($1,$2,$3,$4,$5,$6)
  ON CONFLICT(user_id,conversation_id,thread_root_id) DO UPDATE SET draft=excluded.draft,anchor_id=excluded.anchor_id,version=excluded.version`, uid, q.ConversationId, q.ThreadRootId, out.Draft, out.AnchorId, out.Version)
		return err
	})
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(out), nil
}

func (h Workspace) InboxSettings(ctx context.Context, r *connect.Request[api.InboxSettingsRequest]) (*connect.Response[api.InboxSettingsResponse], error) {
	uid, q := middleware.MustFromContext(ctx).UserID, r.Msg
	out := new(api.InboxSettingsResponse)
	row := h.Messages.repo.pg.QueryRow
	var err error
	if q.Keywords == nil && q.SharePresence == nil {
		err = row(ctx, "SELECT inbox_keywords,presence_since>0 FROM users WHERE id=$1 AND NOT retired", uid).Scan(&out.Keywords, &out.SharePresence)
	} else {
		err = row(ctx, `UPDATE users SET inbox_keywords=COALESCE($2,inbox_keywords),presence_since=CASE WHEN $3::boolean IS NULL THEN presence_since WHEN NOT $3 THEN 0 WHEN presence_since=0 THEN $4 ELSE presence_since END WHERE id=$1 AND NOT retired RETURNING inbox_keywords,presence_since>0`, uid, q.Keywords, q.SharePresence, time.Now().UnixMilli()).Scan(&out.Keywords, &out.SharePresence)
	}
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(out), nil
}

func (h Workspace) GetPresence(ctx context.Context, r *connect.Request[api.GetPresenceRequest]) (*connect.Response[api.GetPresenceResponse], error) {
	uid, peer := middleware.MustFromContext(ctx).UserID, r.Msg.UserId
	repo := h.Messages.repo
	out := new(api.GetPresenceResponse)
	_, err := repo.activityPeer(ctx, model.PrivateConversationID(uid, peer), uid)
	if errors.Is(err, kxerr.ErrNotConversationMember) {
		return connect.NewResponse(out), nil
	}
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	var since int64
	err = repo.pg.QueryRow(ctx, "SELECT presence_since FROM users WHERE id=$1 AND NOT retired", peer).Scan(&since)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	if since == 0 {
		return connect.NewResponse(out), nil
	}
	rows, err := repo.pg.Query(ctx, "SELECT device_id,session_id FROM device_sessions WHERE user_id=$1", peer)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	keys, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (string, error) {
		var d, s string
		err := row.Scan(&d, &s)
		return session.OnlineKey(peer, d, s), err
	})
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	if len(keys) > 0 {
		n, err := repo.rdb.Exists(ctx, keys...).Result()
		if err != nil {
			return nil, kxerr.ToConnect(err)
		}
		out.Online = n > 0
	}
	out.Visible = true
	if seen, err := repo.rdb.Get(ctx, session.LastSeenKey(peer)).Int64(); err == nil && seen >= since {
		out.LastActiveAt = seen
	}
	return connect.NewResponse(out), nil
}
