package contact

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/model"
	"github.com/nyaruka/phonenumbers"
)

// Repository defines database operations for contacts, friend requests,
// and blocked users.
type Repository interface {
	// ── Friend requests ──
	CreateFriendRequest(ctx context.Context, fromUserID, toUserID int32, message string) (int64, error)
	FindFriendRequestByID(ctx context.Context, id int64) (*model.FriendRequest, error)
	FindPendingBetween(ctx context.Context, userA, userB int32) (*model.FriendRequest, error)
	ListPendingRequests(ctx context.Context, toUserID int32, beforeTime *int64, limit int) ([]*model.FriendRequest, error)
	UpdateFriendRequestStatus(ctx context.Context, id int64, status sharedv1.FriendRequestStatus) error
	CancelPendingBetween(ctx context.Context, userA, userB int32) error

	// ── Contacts ──
	CreateContactPairTx(ctx context.Context, userA, userB int32) (bool, error)
	FindContact(ctx context.Context, userID, contactUserID int32) (*model.Contact, error)
	ListContacts(ctx context.Context, userID int32, afterID *int32, limit int) ([]*model.Contact, error)
	CountContacts(ctx context.Context, userID int32) (int32, error)
	DeleteContact(ctx context.Context, userID, contactUserID int32) error
	UpdateAlias(ctx context.Context, userID, contactUserID int32, alias *string) error

	// ── Blocked users ──
	CreateBlock(ctx context.Context, userID, blockedUserID int32) error
	FindBlock(ctx context.Context, userID, blockedUserID int32) (*model.BlockedUser, error)
	IsEitherBlocked(ctx context.Context, userA, userB int32) (bool, error)
	DeleteBlock(ctx context.Context, userID, blockedUserID int32) error
	ListBlocked(ctx context.Context, userID int32) ([]*model.BlockedUser, error)

	// ── Search ──
	SearchUsers(ctx context.Context, callerUserID int32, query string, accountType apiv1.SearchAccountType) ([]*model.SearchResultItem, error)

	// ── Transactional compound operations ──
	AcceptFriendRequestTx(ctx context.Context, requestID int64, fromUserID, toUserID int32) error
	BlockUserTx(ctx context.Context, userID, targetUserID int32) error
}

// PGRepo implements Repository using PostgreSQL.
type PGRepo struct {
	pool *pgxpool.Pool
}

var _ Repository = (*PGRepo)(nil)

func NewPGRepo(pool *pgxpool.Pool) *PGRepo {
	return &PGRepo{pool: pool}
}

// ── Friend requests ──

func (r *PGRepo) CreateFriendRequest(ctx context.Context, fromUserID, toUserID int32, message string) (int64, error) {
	var id int64
	err := r.pool.QueryRow(ctx, `
		INSERT INTO friend_requests (from_user_id, to_user_id, message, status, created_at)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id`,
		fromUserID, toUserID, message,
		sharedv1.FriendRequestStatus_FRIEND_REQUEST_STATUS_PENDING,
		time.Now().UnixMilli(),
	).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("create friend request: %w", err)
	}
	return id, nil
}

func (r *PGRepo) FindFriendRequestByID(ctx context.Context, id int64) (*model.FriendRequest, error) {
	var req model.FriendRequest
	err := r.pool.QueryRow(ctx, `
		SELECT id, from_user_id, to_user_id, message, status, created_at, handled_at
		FROM friend_requests WHERE id = $1`, id,
	).Scan(&req.ID, &req.FromUserID, &req.ToUserID, &req.Message, &req.Status, &req.CreatedAt, &req.HandledAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find friend request: %w", err)
	}
	return &req, nil
}

func (r *PGRepo) FindPendingBetween(ctx context.Context, userA, userB int32) (*model.FriendRequest, error) {
	var req model.FriendRequest
	err := r.pool.QueryRow(ctx, `
		SELECT id, from_user_id, to_user_id, message, status, created_at, handled_at
		FROM friend_requests
		WHERE status = $1
		  AND ((from_user_id = $2 AND to_user_id = $3) OR (from_user_id = $3 AND to_user_id = $2))
		LIMIT 1`,
		sharedv1.FriendRequestStatus_FRIEND_REQUEST_STATUS_PENDING, userA, userB,
	).Scan(&req.ID, &req.FromUserID, &req.ToUserID, &req.Message, &req.Status, &req.CreatedAt, &req.HandledAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find pending between: %w", err)
	}
	return &req, nil
}

func (r *PGRepo) ListPendingRequests(ctx context.Context, toUserID int32, beforeTime *int64, limit int) ([]*model.FriendRequest, error) {
	if limit <= 0 {
		limit = 20
	}
	query := `SELECT id, from_user_id, to_user_id, message, status, created_at, handled_at
		FROM friend_requests WHERE to_user_id = $1 AND status = $2`
	args := []any{toUserID, sharedv1.FriendRequestStatus_FRIEND_REQUEST_STATUS_PENDING}

	if beforeTime != nil {
		query += ` AND created_at < $3 ORDER BY created_at DESC LIMIT $4`
		args = append(args, *beforeTime, limit+1)
	} else {
		query += ` ORDER BY created_at DESC LIMIT $3`
		args = append(args, limit+1)
	}

	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list pending requests: %w", err)
	}
	defer rows.Close()

	var reqs []*model.FriendRequest
	for rows.Next() {
		var req model.FriendRequest
		if err = rows.Scan(&req.ID, &req.FromUserID, &req.ToUserID, &req.Message, &req.Status, &req.CreatedAt, &req.HandledAt); err != nil {
			return nil, fmt.Errorf("scan friend request: %w", err)
		}
		reqs = append(reqs, &req)
	}
	return reqs, rows.Err()
}

func (r *PGRepo) UpdateFriendRequestStatus(ctx context.Context, id int64, status sharedv1.FriendRequestStatus) error {
	result, err := r.pool.Exec(ctx, `
        UPDATE friend_requests SET status = $1, handled_at = $2 WHERE id = $3 AND status = $4`,
		status, time.Now().UnixMilli(), id, sharedv1.FriendRequestStatus_FRIEND_REQUEST_STATUS_PENDING,
	)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return kxerr.ErrFriendRequestHandled
	}
	return nil
}

func (r *PGRepo) CancelPendingBetween(ctx context.Context, userA, userB int32) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE friend_requests SET status = $1, handled_at = $2
		WHERE status = $3
		  AND ((from_user_id = $4 AND to_user_id = $5) OR (from_user_id = $5 AND to_user_id = $4))`,
		sharedv1.FriendRequestStatus_FRIEND_REQUEST_STATUS_REJECTED, time.Now().UnixMilli(),
		sharedv1.FriendRequestStatus_FRIEND_REQUEST_STATUS_PENDING, userA, userB,
	)
	return err
}

// ── Contacts ──

// CreateContactPairTx atomically inserts bidirectional contact records.
// It returns true only when new rows were actually inserted, false if
// the pair already existed (ON CONFLICT DO NOTHING).
func (r *PGRepo) CreateContactPairTx(ctx context.Context, userA, userB int32) (bool, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	now := time.Now().UnixMilli()
	tagA, err := tx.Exec(ctx, `
		INSERT INTO contacts (user_id, contact_user_id, created_at) VALUES ($1, $2, $3)
		ON CONFLICT (user_id, contact_user_id) DO NOTHING`,
		userA, userB, now)
	if err != nil {
		return false, fmt.Errorf("create contact A→B: %w", err)
	}
	tagB, err := tx.Exec(ctx, `
		INSERT INTO contacts (user_id, contact_user_id, created_at) VALUES ($1, $2, $3)
		ON CONFLICT (user_id, contact_user_id) DO NOTHING`,
		userB, userA, now)
	if err != nil {
		return false, fmt.Errorf("create contact B→A: %w", err)
	}
	if err = tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit tx: %w", err)
	}
	return tagA.RowsAffected() > 0 || tagB.RowsAffected() > 0, nil
}

func (r *PGRepo) FindContact(ctx context.Context, userID, contactUserID int32) (*model.Contact, error) {
	var c model.Contact
	err := r.pool.QueryRow(ctx, `
		SELECT id, user_id, contact_user_id, COALESCE(alias,''), created_at
		FROM contacts WHERE user_id = $1 AND contact_user_id = $2`,
		userID, contactUserID,
	).Scan(&c.ID, &c.UserID, &c.ContactUserID, &c.Alias, &c.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find contact: %w", err)
	}
	return &c, nil
}

func (r *PGRepo) ListContacts(ctx context.Context, userID int32, afterID *int32, limit int) ([]*model.Contact, error) {
	if limit <= 0 {
		limit = 50
	}
	query := `SELECT id, user_id, contact_user_id, COALESCE(alias,''), created_at
		FROM contacts WHERE user_id = $1`
	args := []any{userID}

	if afterID != nil {
		query += ` AND contact_user_id > $2 ORDER BY contact_user_id ASC LIMIT $3`
		args = append(args, *afterID, limit+1)
	} else {
		query += ` ORDER BY contact_user_id ASC LIMIT $2`
		args = append(args, limit+1)
	}

	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list contacts: %w", err)
	}
	defer rows.Close()

	var contacts []*model.Contact
	for rows.Next() {
		var c model.Contact
		if err = rows.Scan(&c.ID, &c.UserID, &c.ContactUserID, &c.Alias, &c.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan contact: %w", err)
		}
		contacts = append(contacts, &c)
	}
	return contacts, rows.Err()
}

func (r *PGRepo) CountContacts(ctx context.Context, userID int32) (int32, error) {
	var count int32
	err := r.pool.QueryRow(ctx, `SELECT COUNT(*) FROM contacts WHERE user_id = $1`, userID).Scan(&count)
	return count, err
}

func (r *PGRepo) DeleteContact(ctx context.Context, userID, contactUserID int32) error {
	_, err := r.pool.Exec(ctx, `DELETE FROM contacts WHERE user_id = $1 AND contact_user_id = $2`, userID, contactUserID)
	return err
}

func (r *PGRepo) UpdateAlias(ctx context.Context, userID, contactUserID int32, alias *string) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE contacts SET alias = $1 WHERE user_id = $2 AND contact_user_id = $3`,
		alias, userID, contactUserID,
	)
	return err
}

// ── Blocked users ──

func (r *PGRepo) CreateBlock(ctx context.Context, userID, blockedUserID int32) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO blocked_users (user_id, blocked_user_id, blocked_at)
		VALUES ($1, $2, $3)`,
		userID, blockedUserID, time.Now().UnixMilli(),
	)
	if err != nil {
		return fmt.Errorf("create block: %w", err)
	}
	return nil
}

func (r *PGRepo) FindBlock(ctx context.Context, userID, blockedUserID int32) (*model.BlockedUser, error) {
	var b model.BlockedUser
	err := r.pool.QueryRow(ctx, `
		SELECT id, user_id, blocked_user_id, blocked_at
		FROM blocked_users WHERE user_id = $1 AND blocked_user_id = $2`,
		userID, blockedUserID,
	).Scan(&b.ID, &b.UserID, &b.BlockedUserID, &b.BlockedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find block: %w", err)
	}
	return &b, nil
}

func (r *PGRepo) IsEitherBlocked(ctx context.Context, userA, userB int32) (bool, error) {
	var exists bool
	err := r.pool.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM blocked_users
			WHERE (user_id = $1 AND blocked_user_id = $2)
			   OR (user_id = $2 AND blocked_user_id = $1)
		)`, userA, userB,
	).Scan(&exists)
	return exists, err
}

func (r *PGRepo) DeleteBlock(ctx context.Context, userID, blockedUserID int32) error {
	_, err := r.pool.Exec(ctx, `DELETE FROM blocked_users WHERE user_id = $1 AND blocked_user_id = $2`, userID, blockedUserID)
	return err
}

func (r *PGRepo) ListBlocked(ctx context.Context, userID int32) ([]*model.BlockedUser, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, user_id, blocked_user_id, blocked_at
		FROM blocked_users WHERE user_id = $1 ORDER BY blocked_at DESC`, userID,
	)
	if err != nil {
		return nil, fmt.Errorf("list blocked: %w", err)
	}
	defer rows.Close()

	var blocked []*model.BlockedUser
	for rows.Next() {
		var b model.BlockedUser
		if err = rows.Scan(&b.ID, &b.UserID, &b.BlockedUserID, &b.BlockedAt); err != nil {
			return nil, fmt.Errorf("scan blocked: %w", err)
		}
		blocked = append(blocked, &b)
	}
	return blocked, rows.Err()
}

// ── Search ──

// searchResultColumns are the SELECT columns for the unified search query.
const searchResultColumns = `u.id, u.username, u.nickname, u.avatar_url, u.signature, u.account_type`

// SearchUsers performs a unified search across users and agents in a
// single query. Filters by account type, excludes the caller and
// blocked users.
//
// For human users: exact match on phone, email, or username (at most 1 result).
// For agents: fuzzy match on nickname and username
// (PUBLIC + ACTIVE only, at most 10 results).
func (r *PGRepo) SearchUsers(ctx context.Context, callerUserID int32, query string, accountType apiv1.SearchAccountType) ([]*model.SearchResultItem, error) {
	includeUsers := accountType != apiv1.SearchAccountType_SEARCH_ACCOUNT_TYPE_AGENT
	includeAgents := accountType != apiv1.SearchAccountType_SEARCH_ACCOUNT_TYPE_USER

	var parts []string
	args := []any{callerUserID} // $1 = callerUserID
	argIdx := 2

	if includeUsers {
		userMatch, matchArgs, nextIdx := buildUserMatchClause(query, argIdx)
		args = append(args, matchArgs...)
		parts = append(parts, fmt.Sprintf(`
			SELECT %s
			FROM users u
			LEFT JOIN agent_profiles a ON a.user_id = u.id
			WHERE u.account_type = %d
			  AND u.id != $1
			  AND NOT EXISTS (
			    SELECT 1 FROM blocked_users
			    WHERE (user_id = $1 AND blocked_user_id = u.id)
			       OR (user_id = u.id AND blocked_user_id = $1)
			  )
			  AND %s
			LIMIT 1`,
			searchResultColumns,
			sharedv1.AccountType_ACCOUNT_TYPE_USER,
			userMatch,
		))
		argIdx = nextIdx
	}

	if includeAgents {
		agentPattern := fmt.Sprintf("$%d", argIdx)
		args = append(args, "%"+escapeLike(query)+"%")

		parts = append(parts, fmt.Sprintf(`
			SELECT %s
			FROM users u
			JOIN agent_profiles a ON a.user_id = u.id
			WHERE u.account_type = %d
			  AND a.status = %d
			  AND a.visibility = %d
			  AND u.id != $1
			  AND NOT EXISTS (
			    SELECT 1 FROM blocked_users
			    WHERE (user_id = $1 AND blocked_user_id = u.id)
			       OR (user_id = u.id AND blocked_user_id = $1)
			  )
			  AND (u.nickname ILIKE %s OR u.username ILIKE %s)
			ORDER BY a.created_at DESC
			LIMIT 10`,
			searchResultColumns,
			sharedv1.AccountType_ACCOUNT_TYPE_AGENT,
			sharedv1.AgentStatus_AGENT_STATUS_ACTIVE,
			sharedv1.AgentVisibility_AGENT_VISIBILITY_PUBLIC,
			agentPattern, agentPattern,
		))
	}

	if len(parts) == 0 {
		return nil, nil
	}

	combined := "(" + parts[0] + ")"
	for i := 1; i < len(parts); i++ {
		combined += " UNION ALL (" + parts[i] + ")"
	}

	rows, err := r.pool.Query(ctx, combined, args...)
	if err != nil {
		return nil, fmt.Errorf("search users: %w", err)
	}
	defer rows.Close()

	var results []*model.SearchResultItem
	for rows.Next() {
		var item model.SearchResultItem
		if err = rows.Scan(
			&item.UserID, &item.Username, &item.Nickname, &item.AvatarURL,
			&item.Signature, &item.AccountType,
		); err != nil {
			return nil, fmt.Errorf("scan search result: %w", err)
		}
		results = append(results, &item)
	}
	return results, rows.Err()
}

// ── Transactional compound operations ──

// AcceptFriendRequestTx atomically updates the friend request status to
// ACCEPTED and creates bidirectional contact records.
func (r *PGRepo) AcceptFriendRequestTx(ctx context.Context, requestID int64, fromUserID, toUserID int32) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	now := time.Now().UnixMilli()

	result, err := tx.Exec(ctx, `
        UPDATE friend_requests SET status = $1, handled_at = $2
        WHERE id = $3 AND status = $4 AND from_user_id = $5 AND to_user_id = $6`,
		sharedv1.FriendRequestStatus_FRIEND_REQUEST_STATUS_ACCEPTED, now, requestID,
		sharedv1.FriendRequestStatus_FRIEND_REQUEST_STATUS_PENDING, fromUserID, toUserID,
	)
	if err != nil {
		return fmt.Errorf("update friend request status: %w", err)
	}
	if result.RowsAffected() == 0 {
		return kxerr.ErrFriendRequestHandled
	}

	// A one-sided deletion leaves the other contact's alias and creation time intact.
	if _, err = tx.Exec(ctx, `
        INSERT INTO contacts (user_id, contact_user_id, created_at)
        VALUES ($1, $2, $3), ($2, $1, $3)
        ON CONFLICT (user_id, contact_user_id) DO NOTHING`,
		fromUserID, toUserID, now,
	); err != nil {
		return fmt.Errorf("create contacts: %w", err)
	}

	return tx.Commit(ctx)
}

// BlockUserTx atomically cancels pending friend requests and creates a
// block record. Contact relationships are preserved — blocking and contacts
// are independent concepts.
func (r *PGRepo) BlockUserTx(ctx context.Context, userID, targetUserID int32) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	now := time.Now().UnixMilli()

	if _, err = tx.Exec(ctx, `
		UPDATE friend_requests SET status = $1, handled_at = $2
		WHERE status = $3
		  AND ((from_user_id = $4 AND to_user_id = $5) OR (from_user_id = $5 AND to_user_id = $4))`,
		sharedv1.FriendRequestStatus_FRIEND_REQUEST_STATUS_REJECTED, now,
		sharedv1.FriendRequestStatus_FRIEND_REQUEST_STATUS_PENDING, userID, targetUserID,
	); err != nil {
		return fmt.Errorf("cancel pending requests: %w", err)
	}

	if _, err = tx.Exec(ctx, `
		INSERT INTO blocked_users (user_id, blocked_user_id, blocked_at) VALUES ($1, $2, $3)`,
		userID, targetUserID, now,
	); err != nil {
		return fmt.Errorf("create block: %w", err)
	}

	return tx.Commit(ctx)
}

// buildUserMatchClause returns the WHERE condition for exact-match
// user search based on query format, along with the query args and
// the next available parameter index.
func buildUserMatchClause(query string, startIdx int) (clause string, args []any, nextIdx int) {
	param := fmt.Sprintf("$%d", startIdx)
	switch {
	case isPhoneNumber(query):
		return fmt.Sprintf("u.phone = %s", param), []any{query}, startIdx + 1
	case isEmail(query):
		return fmt.Sprintf("u.email = %s", param), []any{query}, startIdx + 1
	default:
		return fmt.Sprintf("u.username = %s", param), []any{query}, startIdx + 1
	}
}

func isPhoneNumber(q string) bool {
	num, err := phonenumbers.Parse(q, "")
	if err != nil {
		return false
	}
	return phonenumbers.IsValidNumber(num)
}

func isEmail(q string) bool {
	_, err := mail.ParseAddress(q)
	return err == nil
}

// escapeLike escapes LIKE/ILIKE special characters in user input.
func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// ListContactUserIDs returns all contact user IDs for a user.
func (r *PGRepo) ListContactUserIDs(ctx context.Context, userID int32) ([]int32, error) {
	q := `SELECT contact_user_id FROM contacts WHERE user_id = $1`
	rows, err := r.pool.Query(ctx, q, userID)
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
