package group

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/model"
)

// Repository defines database operations for groups and group_members.
type Repository interface {
	CreateGroup(ctx context.Context, g *model.Group) (int32, error)
	FindGroupByID(ctx context.Context, id int32) (*model.Group, error)
	UpdateGroupStatus(ctx context.Context, id int32, status sharedv1.GroupStatus) error
	UpdateGroupName(ctx context.Context, id int32, name string) error
	UpdateGroupAvatar(ctx context.Context, id int32, avatarURL string) error
	UpdateGroupDescription(ctx context.Context, id int32, description string) error

	SetAdmin(context.Context, int32, int32, int32, bool) error
	IssueInvite(context.Context, int32, int32, []byte) (int64, error)
	Redeem(context.Context, int32, []byte, int32) (*model.GroupMember, int32, error)
	AddMember(ctx context.Context, m *model.GroupMember, limit int32) error
	FindMember(ctx context.Context, groupID, userID int32) (*model.GroupMember, error)
	RemoveMember(ctx context.Context, member *model.GroupMember) (bool, error)
	RemoveAllMembers(ctx context.Context, groupID int32) error
	ListMembers(ctx context.Context, groupID int32, afterID *int32, limit int) ([]*model.GroupMember, error)
	CountMembers(ctx context.Context, groupID int32) (int32, error)
	CountAgents(ctx context.Context, groupID int32) (int32, error)
	ListGroupsByUser(ctx context.Context, userID int32, afterID *int32, limit int) ([]int32, error)
	FindGroupsByIDs(ctx context.Context, ids []int32) ([]*model.Group, error)
	RemoveUserFromAllGroups(ctx context.Context, userID int32) error
	ListMemberIDs(ctx context.Context, groupID int32) ([]int32, error)

	CreateGroupTx(ctx context.Context, g *model.Group, members []*model.GroupMember) (int32, error)
}

// PGRepo implements Repository using PostgreSQL.
type PGRepo struct {
	pool *pgxpool.Pool
}

var _ Repository = (*PGRepo)(nil)

func NewPGRepo(pool *pgxpool.Pool) *PGRepo {
	return &PGRepo{pool: pool}
}

func (r *PGRepo) CreateGroup(ctx context.Context, g *model.Group) (int32, error) {
	var id int32
	err := r.pool.QueryRow(ctx, `
		INSERT INTO groups (name, avatar_url, description, owner_id, status, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`,
		g.Name, g.AvatarURL, g.Description, g.OwnerID, g.Status, g.CreatedAt, g.UpdatedAt,
	).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("create group: %w", err)
	}
	return id, nil
}

func (r *PGRepo) FindGroupByID(ctx context.Context, id int32) (*model.Group, error) {
	var g model.Group
	err := r.pool.QueryRow(ctx, `
		SELECT id, name, avatar_url, description, owner_id, status, created_at, updated_at
		FROM groups WHERE id = $1`, id,
	).Scan(&g.ID, &g.Name, &g.AvatarURL, &g.Description, &g.OwnerID, &g.Status, &g.CreatedAt, &g.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find group: %w", err)
	}
	return &g, nil
}

func (r *PGRepo) UpdateGroupStatus(ctx context.Context, id int32, status sharedv1.GroupStatus) error {
	_, err := r.pool.Exec(ctx, `UPDATE groups SET status = $1, updated_at = $2 WHERE id = $3`, status, time.Now().UnixMilli(), id)
	return err
}

func (r *PGRepo) UpdateGroupName(ctx context.Context, id int32, name string) error {
	_, err := r.pool.Exec(ctx, `UPDATE groups SET name = $1, updated_at = $2 WHERE id = $3`, name, time.Now().UnixMilli(), id)
	return err
}

func (r *PGRepo) UpdateGroupAvatar(ctx context.Context, id int32, avatarURL string) error {
	_, err := r.pool.Exec(ctx, `UPDATE groups SET avatar_url = $1, updated_at = $2 WHERE id = $3`, avatarURL, time.Now().UnixMilli(), id)
	return err
}

func (r *PGRepo) UpdateGroupDescription(ctx context.Context, id int32, description string) error {
	_, err := r.pool.Exec(ctx, `UPDATE groups SET description = $1, updated_at = $2 WHERE id = $3`, description, time.Now().UnixMilli(), id)
	return err
}

func (r *PGRepo) AddMember(ctx context.Context, m *model.GroupMember, limit int32) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if err := lockCapacity(ctx, tx, m.GroupID, limit); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
		INSERT INTO group_members (group_id, user_id, member_type, role, joined_at)
		VALUES ($1, $2, $3, $4, $5)`,
			m.GroupID, m.UserID, m.MemberType, m.Role, m.JoinedAt,
		)
		if err != nil {
			return fmt.Errorf("add member: %w", err)
		}
		return nil
	})
}

func (r *PGRepo) FindMember(ctx context.Context, groupID, userID int32) (*model.GroupMember, error) {
	var m model.GroupMember
	err := r.pool.QueryRow(ctx, `
		SELECT id, group_id, user_id, member_type, role, joined_at
		FROM group_members WHERE group_id = $1 AND user_id = $2`, groupID, userID,
	).Scan(&m.ID, &m.GroupID, &m.UserID, &m.MemberType, &m.Role, &m.JoinedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find member: %w", err)
	}
	return &m, nil
}

func (r *PGRepo) RemoveMember(ctx context.Context, member *model.GroupMember) (bool, error) {
	// A stale request must not remove a membership created by a later invitation.
	tag, err := r.pool.Exec(ctx, `DELETE FROM group_members WHERE group_id = $1 AND user_id = $2 AND id = $3`,
		member.GroupID, member.UserID, member.ID)
	return tag.RowsAffected() == 1, err
}

func (r *PGRepo) RemoveAllMembers(ctx context.Context, groupID int32) error {
	_, err := r.pool.Exec(ctx, `DELETE FROM group_members WHERE group_id = $1`, groupID)
	return err
}

func (r *PGRepo) ListMembers(ctx context.Context, groupID int32, afterID *int32, limit int) ([]*model.GroupMember, error) {
	if limit <= 0 {
		limit = 50
	}
	query := `SELECT id, group_id, user_id, member_type, role, joined_at
		FROM group_members WHERE group_id = $1`
	args := []any{groupID}

	if afterID != nil {
		query += ` AND user_id > $2 ORDER BY user_id ASC LIMIT $3`
		args = append(args, *afterID, limit+1)
	} else {
		query += ` ORDER BY user_id ASC LIMIT $2`
		args = append(args, limit+1)
	}

	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list members: %w", err)
	}
	defer rows.Close()

	var members []*model.GroupMember
	for rows.Next() {
		var m model.GroupMember
		if err = rows.Scan(&m.ID, &m.GroupID, &m.UserID, &m.MemberType, &m.Role, &m.JoinedAt); err != nil {
			return nil, fmt.Errorf("scan member: %w", err)
		}
		members = append(members, &m)
	}
	return members, rows.Err()
}

func (r *PGRepo) CountMembers(ctx context.Context, groupID int32) (int32, error) {
	var count int32
	err := r.pool.QueryRow(ctx, `SELECT COUNT(*) FROM group_members WHERE group_id = $1`, groupID).Scan(&count)
	return count, err
}

func (r *PGRepo) CountAgents(ctx context.Context, groupID int32) (int32, error) {
	var count int32
	err := r.pool.QueryRow(ctx, `SELECT COUNT(*) FROM group_members WHERE group_id = $1 AND member_type = $2`, groupID, sharedv1.AccountType_ACCOUNT_TYPE_AGENT).Scan(&count)
	return count, err
}

func (r *PGRepo) ListGroupsByUser(ctx context.Context, userID int32, afterID *int32, limit int) ([]int32, error) {
	if limit <= 0 {
		limit = 50
	}
	query := `SELECT group_id FROM group_members WHERE user_id = $1`
	args := []any{userID}

	if afterID != nil {
		query += ` AND group_id > $2 ORDER BY group_id ASC LIMIT $3`
		args = append(args, *afterID, limit+1)
	} else {
		query += ` ORDER BY group_id ASC LIMIT $2`
		args = append(args, limit+1)
	}

	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list groups by user: %w", err)
	}
	defer rows.Close()

	var ids []int32
	for rows.Next() {
		var id int32
		if err = rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan group id: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (r *PGRepo) FindGroupsByIDs(ctx context.Context, ids []int32) ([]*model.Group, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := r.pool.Query(ctx, `
		SELECT id, name, avatar_url, description, owner_id, status, created_at, updated_at
		FROM groups WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, fmt.Errorf("find groups by ids: %w", err)
	}
	defer rows.Close()

	var groups []*model.Group
	for rows.Next() {
		var g model.Group
		if err = rows.Scan(&g.ID, &g.Name, &g.AvatarURL, &g.Description, &g.OwnerID, &g.Status, &g.CreatedAt, &g.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan group: %w", err)
		}
		groups = append(groups, &g)
	}
	return groups, rows.Err()
}

func (r *PGRepo) RemoveUserFromAllGroups(ctx context.Context, userID int32) error {
	_, err := r.pool.Exec(ctx, `DELETE FROM group_members WHERE user_id = $1`, userID)
	return err
}

// CreateGroupTx atomically creates a group and adds all members
// (including the owner) in a single transaction.
func (r *PGRepo) CreateGroupTx(ctx context.Context, g *model.Group, members []*model.GroupMember) (int32, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	var id int32
	err = tx.QueryRow(ctx, `
		INSERT INTO groups (name, avatar_url, description, owner_id, status, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`,
		g.Name, g.AvatarURL, g.Description, g.OwnerID, g.Status, g.CreatedAt, g.UpdatedAt,
	).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("create group: %w", err)
	}

	for _, m := range members {
		m.GroupID = id
		if _, err = tx.Exec(ctx, `
			INSERT INTO group_members (group_id, user_id, member_type, role, joined_at)
			VALUES ($1, $2, $3, $4, $5)`,
			m.GroupID, m.UserID, m.MemberType, m.Role, m.JoinedAt,
		); err != nil {
			return 0, fmt.Errorf("add member %d: %w", m.UserID, err)
		}
	}

	if err = tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit tx: %w", err)
	}
	return id, nil
}

func (r *PGRepo) ListMemberIDs(ctx context.Context, groupID int32) ([]int32, error) {
	q := `SELECT user_id FROM group_members WHERE group_id = $1`
	rows, err := r.pool.Query(ctx, q, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int32
	for rows.Next() {
		var id int32
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
