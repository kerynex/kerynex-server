package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
)

func (p postgres) UpsertMessage(ctx context.Context, env *sharedv1.MessageEnvelope) error {
	args, err := messageArgs(env)
	if err != nil {
		return err
	}
	result, err := p.pool.Exec(ctx, insertMessage+`($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
 ON CONFLICT (conversation_id,message_id) DO UPDATE SET
 sender_id=excluded.sender_id,msg_type=excluded.msg_type,body=excluded.body,status=excluded.status,

 metadata=excluded.metadata,updated_at=excluded.updated_at,edited=excluded.edited,
 created_at=excluded.created_at,client_message_id=excluded.client_message_id
 WHERE messages.sender_id=excluded.sender_id AND messages.client_message_id=excluded.client_message_id
 AND messages.reply_to_message_id=excluded.reply_to_message_id
 AND messages.thread_root_id IS NOT DISTINCT FROM excluded.thread_root_id`, args...)
	if err == nil && result.RowsAffected() != 1 {
		return fmt.Errorf("message identity conflict")
	}
	return err
}

func (p postgres) GetMessage(ctx context.Context, conv, id int64) (*sharedv1.MessageEnvelope, error) {
	var r record
	err := p.pool.QueryRow(ctx, "SELECT "+columns+" FROM messages WHERE conversation_id=$1 AND message_id=$2", conv, id).Scan(r.fields()...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get message: %w", err)
	}
	return r.envelope(conv)
}

func (p postgres) History(ctx context.Context, user int32, conv int64, w Window) ([]*sharedv1.MessageEnvelope, error) {
	q := "SELECT " + columns + ` FROM messages m WHERE m.conversation_id=$1 AND m.message_id>$2 AND m.message_id<=$3
 AND NOT EXISTS (SELECT 1 FROM user_message_deltas d WHERE d.user_id=$4 AND d.conversation_id=m.conversation_id
 AND d.message_id=m.message_id AND d.op_type=1)`
	args := []any{conv, w.After, w.Through, user, w.Limit}
	if w.ThreadRootID > 0 {
		q += " AND m.thread_root_id=$6"
		args = append(args, w.ThreadRootID)
	}
	q += " ORDER BY m.message_id"
	if w.Forward {
		q += " ASC"
	} else {
		q += " DESC"
	}
	rows, err := p.pool.Query(ctx, q+" LIMIT $5", args...)
	if err != nil {
		return nil, fmt.Errorf("message history: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*sharedv1.MessageEnvelope, error) {
		var r record
		if err := row.Scan(r.fields()...); err != nil {
			return nil, err
		}
		return r.envelope(conv)
	})
}

func (p postgres) VisibleByIDs(ctx context.Context, user int32, conv int64, ids []int64) (map[int64]*sharedv1.MessageEnvelope, error) {
	rows, err := p.pool.Query(ctx, "SELECT "+columns+` FROM messages m WHERE m.conversation_id=$1 AND m.message_id=ANY($2)
     AND NOT EXISTS (SELECT 1 FROM user_message_deltas d WHERE d.user_id=$3 AND d.conversation_id=m.conversation_id AND d.message_id=m.message_id AND d.op_type=1)`, conv, ids, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[int64]*sharedv1.MessageEnvelope, len(ids))
	for rows.Next() {
		var r record
		if err := rows.Scan(r.fields()...); err != nil {
			return nil, err
		}
		e, err := r.envelope(conv)
		if err != nil {
			return nil, err
		}
		result[r.id] = e
	}
	return result, rows.Err()
}

func (p postgres) DeleteUserMessages(ctx context.Context, user int32, conv int64, ids []int64) (int32, error) {
	_, err := p.pool.Exec(ctx, `INSERT INTO user_message_deltas(user_id,conversation_id,message_id,op_type,updated_at)
 SELECT DISTINCT $1::bigint,$2::bigint,id,1,$4::bigint FROM unnest($3::bigint[]) AS t(id)
 ON CONFLICT (user_id,conversation_id,message_id) DO UPDATE SET op_type=1, updated_at=excluded.updated_at`, user, conv, ids, time.Now().UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("delete messages: %w", err)
	}
	return int32(len(ids)), nil //nolint:gosec // bounded by RPC validation
}

func (p postgres) GetCurrentSN(ctx context.Context, user int32) (int32, error) {
	var sn int32
	err := p.pool.QueryRow(ctx, "SELECT COALESCE(MAX(sn),0) FROM user_updates WHERE user_id=$1", user).Scan(&sn)
	return sn, err
}

func (p postgres) InsertUpdate(ctx context.Context, user, sn int32, body []byte) (bool, error) {
	result, err := p.pool.Exec(ctx, `INSERT INTO user_updates(user_id,sn,body,created_at) VALUES ($1,$2,$3,$4)
        ON CONFLICT (user_id,sn) DO NOTHING`, user, sn, body, time.Now().UnixMilli())
	return result.RowsAffected() == 1, err
}

func (p postgres) GetDifference(ctx context.Context, user, after int32, maxBatch int) ([]*sharedv1.SnUpdate, error) {
	rows, err := p.pool.Query(ctx, `SELECT body FROM user_updates WHERE user_id=$1 AND sn>$2 ORDER BY sn LIMIT $3`, user, after, maxBatch+1)
	if err != nil {
		return nil, fmt.Errorf("get updates: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*sharedv1.SnUpdate, error) {
		var body []byte
		if err := row.Scan(&body); err != nil {
			return nil, err
		}
		return decodeUpdate(body)
	})
}
