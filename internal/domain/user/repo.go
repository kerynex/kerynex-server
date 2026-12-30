package user

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	"github.com/kerynex/kerynex-server/internal/model"
)

// Repository defines all database operations for the users table.
// Shared across modules (auth, user, contact, etc.) to ensure one
// table is owned by one repository.
type Repository interface {
	FindByPhone(ctx context.Context, phone string) (*model.User, error)
	FindByEmail(ctx context.Context, email string) (*model.User, error)
	FindByID(ctx context.Context, id int32) (*model.User, error)
	FindByUsername(ctx context.Context, username string) (*model.User, error)
	FindByIDs(ctx context.Context, ids []int32) ([]*model.User, error)
	FindByIDsFiltered(ctx context.Context, callerUserID int32, ids []int32) ([]*model.User, error)
	Create(ctx context.Context, u *model.User) (int32, error)
	UpdateProfile(ctx context.Context, userID int32, nickname, signature, avatarURL *string) error
	SetUsername(ctx context.Context, userID int32, username string) error
}

const userColumns = `id, username, COALESCE(phone,''), COALESCE(email,''),
	COALESCE(password_hash,''), nickname, avatar_url, signature,
	username_changed_at, account_type, created_at, updated_at`

const maxCreateRetries = 3

// PGRepo implements UserRepository using PostgreSQL.
type PGRepo struct {
	pool *pgxpool.Pool
}

var _ Repository = (*PGRepo)(nil)

func NewPGRepo(pool *pgxpool.Pool) *PGRepo {
	return &PGRepo{pool: pool}
}

func (r *PGRepo) FindByPhone(ctx context.Context, phone string) (*model.User, error) {
	return r.scanUser(ctx, `SELECT `+userColumns+` FROM users WHERE phone = $1`, phone)
}

func (r *PGRepo) FindByEmail(ctx context.Context, email string) (*model.User, error) {
	return r.scanUser(ctx, `SELECT `+userColumns+` FROM users WHERE email = $1`, email)
}

func (r *PGRepo) FindByID(ctx context.Context, id int32) (*model.User, error) {
	return r.scanUser(ctx, `SELECT `+userColumns+` FROM users WHERE id = $1`, id)
}

func (r *PGRepo) FindByUsername(ctx context.Context, username string) (*model.User, error) {
	return r.scanUser(ctx, `SELECT `+userColumns+` FROM users WHERE username = $1`, username)
}

func (r *PGRepo) FindByIDs(ctx context.Context, ids []int32) ([]*model.User, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+userColumns+` FROM users WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, fmt.Errorf("find users by ids: %w", err)
	}
	defer rows.Close()

	var users []*model.User
	for rows.Next() {
		u, err := scanUserRow(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

// FindByIDsFiltered returns users by IDs, excluding deleted agents and
// private agents not created by the caller.
func (r *PGRepo) FindByIDsFiltered(ctx context.Context, callerUserID int32, ids []int32) ([]*model.User, error) {
	q := `SELECT u.id, u.username, COALESCE(u.phone,''), COALESCE(u.email,''),
		COALESCE(u.password_hash,''), u.nickname, u.avatar_url, u.signature,
		u.username_changed_at, u.account_type, u.created_at, u.updated_at
		FROM users u
		LEFT JOIN agent_profiles ap ON u.id = ap.user_id AND u.account_type = 2
		WHERE u.id = ANY($1)
		  AND (u.account_type != 2 OR (
		      COALESCE(ap.status, 1) != 2
		      AND (COALESCE(ap.visibility, 1) != 2 OR ap.creator_user_id = $2)
		  ))`
	rows, err := r.pool.Query(ctx, q, ids, callerUserID)
	if err != nil {
		return nil, fmt.Errorf("find users by ids filtered: %w", err)
	}
	defer rows.Close()

	var users []*model.User
	for rows.Next() {
		u, err := scanUserRow(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

var ErrIdentityExists = errors.New("identity already registered")

func (r *PGRepo) Create(ctx context.Context, u *model.User) (int32, error) {
	for range maxCreateRetries {
		username := u.Username
		if username == "" {
			var err error
			username, err = randomUsername()
			if err != nil {
				return 0, fmt.Errorf("generate username: %w", err)
			}
		}

		nickname := u.Nickname
		if nickname == "" {
			nickname = username
		}

		var id int32
		err := r.pool.QueryRow(ctx, `
			INSERT INTO users (username, phone, email, password_hash, nickname,
				avatar_url, signature, username_changed_at, account_type,
				created_at, updated_at)
			VALUES ($1, NULLIF($2,''), NULLIF($3,''), NULLIF($4,''), $5,
				$6, $7, $8, $9, $10, $11)
			RETURNING id`,
			username, u.Phone, u.Email, u.PasswordHash, nickname,
			u.AvatarURL, u.Signature, u.UsernameChangedAt, u.AccountType,
			u.CreatedAt, u.UpdatedAt,
		).Scan(&id)
		if err != nil {
			if isUniqueViolation(err, "users_phone_key") || isUniqueViolation(err, "users_email_key") {
				return 0, ErrIdentityExists
			}
			if isUniqueViolation(err, "users_username_key") {
				if u.Username != "" {
					return 0, kxerr.ErrAgentUsernameTaken
				}
				continue
			}
			return 0, fmt.Errorf("insert user: %w", err)
		}
		u.Username = username
		u.Nickname = nickname
		return id, nil
	}
	return 0, fmt.Errorf("insert user: failed to generate unique username after %d attempts", maxCreateRetries)
}

func (r *PGRepo) UpdateProfile(ctx context.Context, userID int32, nickname, signature, avatarURL *string) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE users SET
			nickname = COALESCE($1, nickname),
			signature = COALESCE($2, signature),
			avatar_url = COALESCE($3, avatar_url),
			updated_at = $4
		WHERE id = $5`,
		nickname, signature, avatarURL, time.Now().UnixMilli(), userID,
	)
	return err
}

func (r *PGRepo) SetUsername(ctx context.Context, userID int32, username string) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE users SET username = $1, username_changed_at = $2, updated_at = $2
		WHERE id = $3`,
		username, time.Now().UnixMilli(), userID,
	)
	if err != nil {
		if isUniqueViolation(err, "users_username_key") {
			return kxerr.ErrUsernameTaken
		}
		return fmt.Errorf("set username: %w", err)
	}
	return nil
}

// ── internals ──

func (r *PGRepo) scanUser(ctx context.Context, query string, args ...any) (*model.User, error) {
	u, err := scanUserRow(r.pool.QueryRow(ctx, query, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return u, err
}

func scanUserRow(row pgx.Row) (*model.User, error) {
	var u model.User
	err := row.Scan(
		&u.ID, &u.Username, &u.Phone, &u.Email,
		&u.PasswordHash, &u.Nickname, &u.AvatarURL, &u.Signature,
		&u.UsernameChangedAt, &u.AccountType, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("scan user: %w", err)
	}
	return &u, nil
}

func randomUsername() (string, error) {
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return "user_" + hex.EncodeToString(buf[:]), nil
}

func isUniqueViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return constraint == "" || pgErr.ConstraintName == constraint
	}
	return false
}
