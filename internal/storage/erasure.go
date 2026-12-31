package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	shared "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"google.golang.org/protobuf/proto"
)

// Redact preserves the identity used by deduplication and thread indexes.
func Redact(m *shared.MessageEnvelope, at int64) {
	m.Body = &shared.MessageBody{Type: shared.MessageType_MESSAGE_TYPE_RECALLED, Content: &shared.MessageBody_Recalled{Recalled: &shared.RecalledContent{}}}
	m.Metadata = nil
	m.Edited = false
	m.UpdatedAt = &at
	if p := m.ReplyTo; p != nil {
		m.ReplyTo = &shared.ReplyContext{MessageId: p.MessageId}
	}
}

// ErasePartition removes the retired user's own private log and deletion markers.
// Other participants retain their sequence numbers.
func (s *Stores) ErasePartition(ctx context.Context, uid int32, conv int64) error {
	if conv == 0 {
		if r, ok := s.Updates.(scylla); ok {
			return r.session.Query("DELETE FROM user_updates WHERE user_id=?", int64(uid)).WithContext(ctx).Exec()
		}
		return nil
	}
	if r, ok := s.Messages.(scylla); ok {
		return r.session.Query("DELETE FROM user_message_deltas WHERE user_id=? AND conversation_id=?", int64(uid), conv).WithContext(ctx).Exec()
	}
	return nil
}

// RewriteUpdate never inserts a missing row, even if both accounts are retiring.
func (s *Stores) RewriteUpdate(ctx context.Context, uid int32, u *shared.SnUpdate) error {
	data, err := proto.Marshal(u)
	if err != nil {
		return err
	}
	switch r := s.Updates.(type) {
	case postgres:
		_, err = r.pool.Exec(ctx, "UPDATE user_updates SET body=$3 WHERE user_id=$1 AND sn=$2", uid, u.Sn, data)
	case scylla:
		_, err = r.session.Query("UPDATE user_updates SET body=? WHERE user_id=? AND sn=? IF EXISTS", data, int64(uid), int(u.Sn)).WithContext(ctx).MapScanCAS(map[string]any{})
	default:
		return fmt.Errorf("unsupported update backend")
	}
	return err
}

func ScrubUpdate(u *shared.SnUpdate, uid int32) bool {
	if m := u.GetMessageEnvelope(); m != nil {
		if m.SenderId == uid {
			Redact(m, time.Now().UnixMilli())
			return true
		}
		if p := m.ReplyTo; p != nil && p.SenderId == uid {
			m.ReplyTo = &shared.ReplyContext{MessageId: p.MessageId}
			return true
		}
	}
	if p := u.GetUserProfileUpdated(); p != nil && p.UserId == uid {
		u.Update = &shared.SnUpdate_UserProfileUpdated{UserProfileUpdated: &shared.UserProfileUpdatedEvent{UserId: uid, NewNickname: proto.String("Deleted account"), NewAvatarUrl: proto.String("")}}
		return true
	}
	if p := u.GetUsernameChanged(); p != nil && p.UserId == uid {
		p.NewUsername = ""
		return true
	}
	if p := u.GetFriendRequestReceived().GetRequest(); p != nil && p.FromUserId == uid {
		p.Message = ""
		return true
	}
	return false
}

func UpdateAuthor(u *shared.SnUpdate) int32 {
	sender := u.GetMessageEnvelope().GetSenderId()
	if p := u.GetUserProfileUpdated(); p != nil {
		sender = p.UserId
	}
	if p := u.GetUsernameChanged(); p != nil {
		sender = p.UserId
	}
	if p := u.GetFriendRequestReceived().GetRequest(); p != nil {
		sender = p.FromUserId
	}
	return sender
}

func Retired(ctx context.Context, pg *pgxpool.Pool, ids []int32) (map[int32]bool, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := pg.Query(ctx, "SELECT id FROM users WHERE retired AND id=ANY($1)", ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int32]bool{}
	for rows.Next() {
		var id int32
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}
