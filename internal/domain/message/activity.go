package message

import (
	"context"
	"slices"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	api "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	shared "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/middleware"
	"github.com/kerynex/kerynex-server/internal/model"
	"github.com/kerynex/kerynex-server/internal/storage"
)

type Activity struct{ Messages *Service }

func (h Activity) ActivitySettings(ctx context.Context, r *connect.Request[api.ActivitySettingsRequest]) (*connect.Response[api.ActivitySettingsResponse], error) {
	uid := middleware.MustFromContext(ctx).UserID
	repo := h.Messages.repo
	out := &api.ActivitySettingsResponse{}
	q := r.Msg
	if q.ShareTyping == nil && q.ShareRead == nil {
		err := repo.pg.QueryRow(ctx, "SELECT share_typing,share_read FROM users WHERE id=$1 AND NOT retired", uid).Scan(&out.ShareTyping, &out.ShareRead)
		if err != nil {
			return nil, kxerr.ToConnect(err)
		}
		return connect.NewResponse(out), nil
	}
	err := pgx.BeginFunc(ctx, repo.pg, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `UPDATE users SET share_typing=COALESCE($2,share_typing),share_read=COALESCE($3,share_read) WHERE id=$1 AND NOT retired RETURNING share_typing,share_read`, uid, q.ShareTyping, q.ShareRead).Scan(&out.ShareTyping, &out.ShareRead); err != nil {
			return err
		}
		if !out.ShareRead {
			_, err := tx.Exec(ctx, "UPDATE user_conversations SET shared_read_id=0 WHERE user_id=$1 AND shared_read_id>0", uid)
			return err
		}
		return nil
	})
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(out), nil
}

// Activity requires a current two-way human relationship even when old history remains visible.
func (r *Repository) activityPeer(ctx context.Context, conv int64, uid int32) (int32, error) {
	ok, err := r.CanSend(ctx, conv, uid)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, kxerr.ErrNotConversationMember
	}
	if conv>>32 == 0 {
		return 0, nil
	}
	peer := model.ConversationPeerID(conv, model.ConversationType(conv), uid)
	err = r.pg.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users u JOIN contacts c ON c.user_id=u.id WHERE u.id=$1 AND u.account_type=1 AND NOT u.retired AND c.contact_user_id=$2)`, peer, uid).Scan(&ok)
	if err != nil {
		return 0, err
	}
	if !ok || peer == uid || conv != model.PrivateConversationID(uid, peer) {
		return 0, kxerr.ErrNotConversationMember
	}
	return peer, nil
}

// Read adjacent IDs in one bounded history window. Sparse requests never scan gaps.
func (r *Repository) activityMessages(ctx context.Context, uid int32, conv int64, ids []int64) (map[int64]*shared.MessageEnvelope, error) {
	result := map[int64]*shared.MessageEnvelope{}
	if len(ids) == 0 {
		return result, nil
	}
	var floor int64
	if err := r.pg.QueryRow(ctx, "SELECT COALESCE(MAX(max_deleted_message_id),0) FROM user_conversations WHERE conversation_id=$1 AND user_id=$2", conv, uid).Scan(&floor); err != nil {
		return nil, err
	}
	pending := slices.Clone(ids)
	slices.Sort(pending)
	for len(pending) > 0 {
		n := 1
		for n < len(pending) && pending[n]-pending[0] < 100 {
			n++
		}
		batch := pending[:n]
		pending = pending[n:]
		if batch[n-1] <= floor {
			continue
		}
		rows, err := r.authorizedHistory(ctx, uid, conv, storage.Window{After: max(floor, batch[0]-1), Through: batch[n-1], Limit: 100})
		if err != nil {
			return nil, err
		}
		for _, m := range rows {
			if m.Body != nil && m.Body.GetRecalled() == nil && slices.Contains(batch, m.MessageId) {
				result[m.MessageId] = m
			}
		}
	}
	return result, nil
}

func (h Activity) ConfirmActivity(ctx context.Context, r *connect.Request[api.ConfirmActivityRequest]) (*connect.Response[api.ConfirmActivityResponse], error) {
	q := r.Msg
	uid := middleware.MustFromContext(ctx).UserID
	repo := h.Messages.repo
	conv := q.ConversationId
	peer, err := repo.activityPeer(ctx, conv, uid)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	var received []int64
	if peer != 0 && len(q.DeliveredIds) > 0 {
		msgs, err := repo.activityMessages(ctx, uid, conv, q.DeliveredIds)
		if err != nil {
			return nil, kxerr.ToConnect(err)
		}
		for id, m := range msgs {
			if m.SenderId == peer {
				received = append(received, id)
			}
		}
	}
	changed := false
	err = pgx.BeginFunc(ctx, repo.pg, func(tx pgx.Tx) error {
		var share bool
		if err := tx.QueryRow(ctx, "SELECT share_read FROM users WHERE id=$1 AND NOT retired FOR SHARE", uid).Scan(&share); err != nil {
			return err
		}
		if share && q.ReadThrough > 0 {
			// Bind group confirmations to a specific membership, never a later rejoin.
			tag, err := tx.Exec(ctx, `INSERT INTO user_conversations AS uc(conversation_id,user_id,shared_read_id,read_membership)
 SELECT c.id,$2,$3,coalesce(g.id,0) FROM conversations c
 LEFT JOIN group_members g ON c.id=g.group_id AND g.user_id=$2
 WHERE c.id=$1 AND c.last_message_id >= $3 AND ((c.id >> 32)<>0 OR g.id IS NOT NULL)
 ON CONFLICT (conversation_id,user_id) DO UPDATE SET shared_read_id=excluded.shared_read_id,read_membership=excluded.read_membership
 WHERE uc.read_membership<>excluded.read_membership OR uc.shared_read_id<excluded.shared_read_id`, conv, uid, q.ReadThrough)
			if err != nil {
				return err
			}
			changed = tag.RowsAffected() > 0
			if !changed {
				// A sync event can arrive before the conversation projection catches up.
				// Let the foreground client retry instead of caching a false success.
				var current bool
				if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM conversations WHERE id=$1 AND last_message_id >= $2)", conv, q.ReadThrough).Scan(&current); err != nil {
					return err
				}
				if !current {
					return kxerr.ErrMessageNotFound
				}
			}
		}
		if len(received) > 0 {
			tag, err := tx.Exec(ctx, `INSERT INTO private_deliveries(conversation_id,message_id,recipient,author)
 SELECT $1,id,$2,$3 FROM unnest($4::bigint[]) id ON CONFLICT DO NOTHING`, conv, uid, peer, received)
			if err != nil {
				return err
			}
			changed = changed || tag.RowsAffected() > 0
		}
		return nil
	})
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	if changed && peer != 0 {
		h.push(ctx, uid, conv, peer, 0, &shared.NonSnUpdate{Update: &shared.NonSnUpdate_ReceiptsChanged{ReceiptsChanged: &shared.ReceiptsChanged{ConversationId: conv}}})
	}
	return connect.NewResponse(&api.ConfirmActivityResponse{}), nil
}

const unblocked = ` NOT EXISTS (SELECT 1 FROM blocked_users b WHERE
 (b.user_id=$2 AND b.blocked_user_id=u.id) OR (b.user_id=u.id AND b.blocked_user_id=$2))`

func (h Activity) GetReceipts(ctx context.Context, r *connect.Request[api.GetReceiptsRequest]) (*connect.Response[api.GetReceiptsResponse], error) {
	uid := middleware.MustFromContext(ctx).UserID
	q := r.Msg
	conv := q.ConversationId
	repo := h.Messages.repo
	peer, err := repo.activityPeer(ctx, conv, uid)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	msgs, err := repo.activityMessages(ctx, uid, conv, q.MessageIds)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	out := &api.GetReceiptsResponse{}
	var ids []int64
	for _, id := range q.MessageIds {
		if m := msgs[id]; m != nil && m.SenderId == uid {
			out.Receipts = append(out.Receipts, &api.MessageReceipt{MessageId: id})
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return connect.NewResponse(out), nil
	}
	if peer != 0 {
		rows, err := repo.pg.Query(ctx, `SELECT message_id FROM private_deliveries WHERE conversation_id=$1 AND recipient=$2 AND message_id=ANY($3)`, conv, peer, ids)
		if err != nil {
			return nil, kxerr.ToConnect(err)
		}
		delivered, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return nil, kxerr.ToConnect(err)
		}
		for _, m := range out.Receipts {
			m.Delivered = slices.Contains(delivered, m.MessageId)
		}
	}
	rows, err := repo.pg.Query(ctx, `SELECT u.id, CASE WHEN $4::boolean THEN coalesce(nullif(u.nickname,''),u.username) ELSE '' END,
 uc.shared_read_id,uc.max_deleted_message_id,coalesce(g.joined_at,0)
 FROM user_conversations uc JOIN users u ON u.id=uc.user_id
 LEFT JOIN group_members g ON g.user_id=u.id AND g.group_id=uc.conversation_id AND g.id=uc.read_membership
 WHERE uc.conversation_id=$1 AND u.id<>$2 AND u.share_read AND NOT u.retired AND u.account_type=1
 AND uc.shared_read_id>0 AND NOT uc.is_deleted AND (u.id=$3 OR g.id IS NOT NULL) AND `+unblocked+` ORDER BY u.id`, conv, uid, peer, q.ListForId != 0)
	if err != nil {
		return nil, kxerr.ToConnect(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int32
		var name string
		var through, floor, joined int64
		if err = rows.Scan(&id, &name, &through, &floor, &joined); err != nil {
			return nil, kxerr.ToConnect(err)
		}
		if peer != 0 && id == peer && through > floor {
			out.PrivateReadThrough = through
		}
		for _, m := range out.Receipts {
			if m.MessageId > through || m.MessageId <= floor || msgs[m.MessageId].CreatedAt < joined {
				continue
			}
			m.ReadCount++
			if q.ListForId == m.MessageId && id > q.AfterUserId {
				if len(out.Readers) < 50 {
					out.Readers = append(out.Readers, &api.ReceiptReader{UserId: id, Name: name})
				} else {
					out.NextUserId = out.Readers[49].UserId
				}
			}
		}
	}
	if err = rows.Err(); err != nil {
		return nil, kxerr.ToConnect(err)
	}
	return connect.NewResponse(out), nil
}
