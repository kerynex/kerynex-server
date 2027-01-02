package group

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	api "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	shared "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/middleware"
	"github.com/kerynex/kerynex-server/internal/model"
)

func (s *Service) requireManager(ctx context.Context, gid, uid int32) (*model.Group, error) {
	g, err := s.requireGroup(ctx, gid)
	if err != nil || g.OwnerID == uid {
		return g, err
	}
	m, err := s.groups.FindMember(ctx, gid, uid)
	if err != nil {
		return nil, err
	}
	if m == nil || m.Role != shared.MemberRole_MEMBER_ROLE_ADMIN {
		return nil, kxerr.ErrNotGroupOwner
	}
	return g, nil
}

// All join paths serialize on the same group row before counting.
func lockCapacity(ctx context.Context, tx pgx.Tx, gid, limit int32) error {
	var id int32
	if err := tx.QueryRow(ctx, "SELECT id FROM groups WHERE id=$1 AND status=1 FOR UPDATE", gid).Scan(&id); err != nil {
		return kxerr.ErrGroupNotFound
	}
	var count int32
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM group_members WHERE group_id=$1", gid).Scan(&count); err != nil {
		return err
	}
	if count >= limit {
		return kxerr.ErrGroupMemberLimit
	}
	return nil
}

func (r *PGRepo) SetAdmin(ctx context.Context, gid, owner, uid int32, admin bool) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		var g int32
		if err := tx.QueryRow(ctx, "SELECT id FROM groups WHERE id=$1 AND owner_id=$2 AND status=1 FOR UPDATE", gid, owner).Scan(&g); err != nil {
			return kxerr.ErrNotGroupOwner
		}
		tag, err := tx.Exec(ctx, "UPDATE group_members SET role=CASE WHEN $3 THEN 3 ELSE 2 END WHERE group_id=$1 AND user_id=$2 AND member_type=1 AND role<>1", gid, uid, admin)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return kxerr.ErrNotGroupMember
		}
		if !admin {
			_, err = tx.Exec(ctx, "DELETE FROM group_invites WHERE group_id=$1 AND issuer=$2", gid, uid)
		}
		return err
	})
}

// Serialize permission changes, group edits and new invitations on the group row.
func lockManager(ctx context.Context, tx pgx.Tx, gid, uid int32) (shared.MemberRole, error) {
	var status int32
	err := tx.QueryRow(ctx, "SELECT status FROM groups WHERE id=$1 FOR UPDATE", gid).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, kxerr.ErrGroupNotFound
	}
	if err != nil {
		return 0, err
	}
	if status != 1 {
		return 0, kxerr.ErrGroupDissolved
	}
	var role shared.MemberRole
	err = tx.QueryRow(ctx, `SELECT role FROM group_members WHERE group_id=$1 AND user_id=$2 AND role IN(1,3) FOR SHARE`, gid, uid).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, kxerr.ErrNotGroupOwner
	}
	return role, err
}

func (r *PGRepo) IssueInvite(ctx context.Context, gid, uid int32, digest []byte) (int64, error) {
	var expires int64
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if _, e := lockManager(ctx, tx, gid, uid); e != nil {
			return e
		}
		if digest == nil {
			_, e := tx.Exec(ctx, "DELETE FROM group_invites WHERE group_id=$1", gid)
			return e
		}
		return tx.QueryRow(ctx, `INSERT INTO group_invites(group_id,digest,issuer,expires_at) VALUES($1,$2,$3,now()+interval '24 hours')
 ON CONFLICT(group_id) DO UPDATE SET digest=excluded.digest,issuer=excluded.issuer,expires_at=excluded.expires_at
 RETURNING (extract(epoch FROM expires_at)*1000)::bigint`, gid, digest, uid).Scan(&expires)
	})
	return expires, err
}

func (r *PGRepo) Redeem(ctx context.Context, uid int32, digest []byte, limit int32) (*model.GroupMember, int32, error) {
	var issuer int32
	member := &model.GroupMember{UserID: uid, MemberType: shared.AccountType_ACCOUNT_TYPE_USER, Role: shared.MemberRole_MEMBER_ROLE_MEMBER, JoinedAt: time.Now().UnixMilli()}
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		var gid int32
		if e := tx.QueryRow(ctx, "SELECT group_id FROM group_invites WHERE digest=$1", digest).Scan(&gid); e != nil {
			return kxerr.ErrGroupNotFound
		}
		member.GroupID = gid
		if e := lockCapacity(ctx, tx, gid, limit); e != nil {
			return e
		}
		e := tx.QueryRow(ctx, `SELECT i.issuer FROM group_invites i JOIN group_members m ON m.group_id=i.group_id AND m.user_id=i.issuer
 JOIN groups g ON g.id=i.group_id WHERE i.group_id=$1 AND i.digest=$2 AND i.expires_at>clock_timestamp()
 AND m.role IN(1,3) AND NOT EXISTS(SELECT 1 FROM blocked_users WHERE
 (user_id=$3 AND blocked_user_id IN (i.issuer,g.owner_id)) OR (blocked_user_id=$3 AND user_id IN (i.issuer,g.owner_id)))
 FOR SHARE OF i,m`, gid, digest, uid).Scan(&issuer)
		if errors.Is(e, pgx.ErrNoRows) {
			return kxerr.ErrGroupNotFound
		}
		if e != nil {
			return e
		}
		tag, e := tx.Exec(ctx, "INSERT INTO group_members(group_id,user_id,member_type,role,joined_at) SELECT $1,id,1,2,$3 FROM users WHERE id=$2 AND NOT retired ON CONFLICT DO NOTHING", gid, uid, member.JoinedAt)
		if e != nil {
			return e
		}
		if tag.RowsAffected() == 0 {
			return kxerr.ErrAlreadyGroupMember
		}
		return nil
	})
	return member, issuer, err
}

func (h *Handler) SetGroupAdmin(ctx context.Context, r *connect.Request[api.SetGroupAdminRequest]) (*connect.Response[api.SetGroupAdminResponse], error) {
	q := r.Msg
	if e := h.svc.groups.SetAdmin(ctx, q.GroupId, middleware.MustFromContext(ctx).UserID, q.UserId, q.Admin); e != nil {
		return nil, kxerr.ToConnect(e)
	}
	return connect.NewResponse(&api.SetGroupAdminResponse{}), nil
}
func (h *Handler) GroupInvite(ctx context.Context, r *connect.Request[api.GroupInviteRequest]) (*connect.Response[api.GroupInviteResponse], error) {
	var token string
	var digest []byte
	if !r.Msg.Revoke {
		var raw [32]byte
		rand.Read(raw[:])
		token = base64.RawURLEncoding.EncodeToString(raw[:])
		hash := sha256.Sum256([]byte(token))
		digest = hash[:]
	}
	expires, e := h.svc.groups.IssueInvite(ctx, r.Msg.GroupId, middleware.MustFromContext(ctx).UserID, digest)
	if e != nil {
		return nil, kxerr.ToConnect(e)
	}
	return connect.NewResponse(&api.GroupInviteResponse{Token: token, ExpiresAt: expires}), nil
}
func (h *Handler) JoinByInvite(ctx context.Context, r *connect.Request[api.JoinByInviteRequest]) (*connect.Response[api.JoinByInviteResponse], error) {
	hash := sha256.Sum256([]byte(r.Msg.Token))
	m, issuer, e := h.svc.groups.Redeem(ctx, middleware.MustFromContext(ctx).UserID, hash[:], h.svc.maxMembers)
	if e != nil {
		return nil, kxerr.ToConnect(e)
	}
	h.svc.publishJoined(ctx, m.GroupID, issuer, []*model.GroupMember{m})
	return connect.NewResponse(&api.JoinByInviteResponse{GroupId: m.GroupID}), nil
}
