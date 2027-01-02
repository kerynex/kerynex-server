package user

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	kxerr "github.com/kerynex/kerynex-proto/errors"
)

// Keep the surrogate ID for shared history. The caller holds the same row lock as login.
func retire(ctx context.Context, tx pgx.Tx, uid int32) error {
	var owns bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM groups WHERE owner_id=$1 AND status=1)
 OR EXISTS(SELECT 1 FROM agent_profiles WHERE creator_user_id=$1 AND status=1)`, uid).Scan(&owns); err != nil {
		return err
	}
	if owns {
		return kxerr.ErrAccountOwnership
	}
	for _, q := range []string{
		"INSERT INTO account_erasure(user_id) VALUES ($1) ON CONFLICT DO NOTHING",
		"DELETE FROM message_reactions WHERE user_id=$1",
		"UPDATE groups SET avatar_url='' WHERE avatar_url IN (SELECT public_url FROM files WHERE uploader_id=$1 AND public_url<>'')",
		"UPDATE users SET avatar_url='' WHERE avatar_url IN (SELECT public_url FROM files WHERE uploader_id=$1 AND public_url<>'')",
		"UPDATE media_cleanup SET due_at=now() WHERE reserved_bytes=0 AND file_id IN(SELECT file_id FROM files WHERE uploader_id=$1)",
		"DELETE FROM follow_up_receipts WHERE user_id=$1",
		"DELETE FROM follow_ups WHERE user_id=$1",
		"DELETE FROM message_marks WHERE user_id=$1",
		"DELETE FROM chat_states WHERE user_id=$1",
		"DELETE FROM group_invites WHERE issuer=$1",
		"DELETE FROM scoped_memories WHERE owner_id=$1 OR agent_id=$1",
		"DELETE FROM agent_tasks WHERE owner_id=$1 OR agent_id=$1",
		"DELETE FROM agent_grants WHERE owner_id=$1",
		"DELETE FROM group_members WHERE user_id=$1",
		"DELETE FROM contacts WHERE user_id=$1 OR contact_user_id=$1",
		"DELETE FROM blocked_users WHERE user_id=$1 OR blocked_user_id=$1",
		"DELETE FROM friend_requests WHERE from_user_id=$1 OR to_user_id=$1",
		"DELETE FROM private_deliveries WHERE author=$1 OR recipient=$1",
		"DELETE FROM user_conversations WHERE user_id=$1",
		"DELETE FROM user_message_deltas WHERE user_id=$1",
		"DELETE FROM user_updates WHERE user_id=$1",
		`UPDATE safety_cases SET reporter=NULL,detail='',response='',receipt_hash=NULL
 WHERE reporter=$1 AND EXISTS (SELECT 1 FROM sending_restrictions WHERE case_id=safety_cases.id)`,
		"DELETE FROM safety_cases WHERE reporter=$1",
		"DELETE FROM sending_restrictions WHERE user_id=$1",
		`UPDATE users SET email=NULL,phone=NULL,password_hash=NULL,username='!retired-'||id,nickname='Deleted account',signature='',avatar_url='',retired=true,inbox_keywords='',presence_since=0,updated_at=(extract(epoch from now())*1000)::bigint WHERE id=$1`,
	} {
		if _, err := tx.Exec(ctx, q, uid); err != nil {
			return err
		}
	}
	return nil
}

// Removal identifies an account incarnation without retaining its email or phone.
type Removal struct {
	ID        int32
	CreatedAt int64
}

func ReplayRemoval(ctx context.Context, tx pgx.Tx, entry Removal) (bool, error) {
	var created int64
	var retired bool
	err := tx.QueryRow(ctx, "SELECT created_at,retired FROM users WHERE id=$1 FOR UPDATE", entry.ID).Scan(&created, &retired)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if created != entry.CreatedAt {
		return false, errors.New("account incarnation mismatch")
	}
	if retired {
		return false, nil
	}
	if err = retire(ctx, tx, entry.ID); err != nil {
		return false, err
	}
	_, err = tx.Exec(ctx, "DELETE FROM device_sessions WHERE user_id=$1", entry.ID)
	return true, err
}
