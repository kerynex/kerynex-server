package sync

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
)

// UserInfoLookup resolves public user info by IDs for push events.
type UserInfoLookup interface {
	GetUsersByIDs(ctx context.Context, ids []int32) ([]*sharedv1.UserInfo, error)
}

// GroupInfoLookup resolves group info by IDs for push events.
type GroupInfoLookup interface {
	GetGroupsByIDs(ctx context.Context, ids []int32) ([]*sharedv1.GroupInfo, error)
}

// EntityRepo implements UserInfoLookup and GroupInfoLookup using
// PostgreSQL. Filters out deleted agents and private agents whose
// creator is not in the requested set.
type EntityRepo struct {
	pool *pgxpool.Pool
}

// NewEntityRepo creates a new entity repository.
func NewEntityRepo(pool *pgxpool.Pool) *EntityRepo {
	return &EntityRepo{pool: pool}
}

// GetUsersByIDs returns UserInfo for the given IDs. Excludes deleted
// agents (status=DELETED) but includes private agents — the caller
// (push event recipient) may be the agent's creator and needs to see it.
func (r *EntityRepo) GetUsersByIDs(ctx context.Context, ids []int32) ([]*sharedv1.UserInfo, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	accountAgent := int32(sharedv1.AccountType_ACCOUNT_TYPE_AGENT)
	statusDeleted := int32(sharedv1.AgentStatus_AGENT_STATUS_DELETED)
	q := `SELECT u.id, u.username, u.nickname, u.avatar_url, u.account_type, u.signature
		FROM users u
		LEFT JOIN agent_profiles ap ON u.id = ap.user_id AND u.account_type = $2
		WHERE u.id = ANY($1)
		  AND (u.account_type != $2 OR COALESCE(ap.status, 0) != $3)`
	rows, err := r.pool.Query(ctx, q, ids, accountAgent, statusDeleted)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var users []*sharedv1.UserInfo
	for rows.Next() {
		var u sharedv1.UserInfo
		if err := rows.Scan(&u.UserId, &u.Username, &u.Nickname, &u.AvatarUrl, &u.AccountType, &u.Signature); err != nil {
			continue
		}
		users = append(users, &u)
	}
	return users, rows.Err()
}

// GetGroupsByIDs returns GroupInfo for the given IDs.
func (r *EntityRepo) GetGroupsByIDs(ctx context.Context, ids []int32) ([]*sharedv1.GroupInfo, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	q := `SELECT id, name, avatar_url, description, created_at, owner_id, status
		FROM groups WHERE id = ANY($1)`
	rows, err := r.pool.Query(ctx, q, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var groups []*sharedv1.GroupInfo
	for rows.Next() {
		var g sharedv1.GroupInfo
		if err := rows.Scan(&g.GroupId, &g.Name, &g.AvatarUrl, &g.Description, &g.CreatedAt, &g.OwnerId, &g.Status); err != nil {
			continue
		}
		groups = append(groups, &g)
	}
	return groups, rows.Err()
}
