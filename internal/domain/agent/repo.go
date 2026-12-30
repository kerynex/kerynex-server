package agent

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kerynex/kerynex-server/internal/model"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
)

// Repository defines database operations for agent_profiles.
type Repository interface {
	FindByUserID(ctx context.Context, userID int32) (*model.AgentProfile, error)
	FindByTokenHash(ctx context.Context, tokenHash string) (*model.AgentProfile, error)
	FindByUsername(ctx context.Context, username string) (*model.AgentProfile, error)
	ListByCreator(ctx context.Context, creatorUserID int32) ([]*model.AgentProfile, error)
	ListFeatured(ctx context.Context, limit int) ([]*model.AgentProfile, error)
	CreateWithUser(ctx context.Context, u *model.User, creatorUserID int32, tokenHash, tokenPrefix, secretKey string, isSystem bool) (int32, error)
	UpdateProfile(ctx context.Context, userID int32, name, avatarURL *string, visibility *sharedv1.AgentVisibility, ipWhitelist []string) error
	UpdateStatus(ctx context.Context, userID int32, status sharedv1.AgentStatus) error
	UpdateTokenHash(ctx context.Context, userID int32, tokenHash, tokenPrefix string) error
	UpdateWebhook(ctx context.Context, userID int32, url string) error
	ClearWebhook(ctx context.Context, userID int32) error
	UpdateCommands(ctx context.Context, userID int32, commands []byte) error
	UpdateDeliveryMode(ctx context.Context, userID int32, mode sharedv1.AgentDeliveryMode) error
	UpdateMiniApp(ctx context.Context, userID int32, enabled bool, url string, allowedOrigins []string, permissions int16) error
	UpdateSecretKey(ctx context.Context, userID int32, secretKey string) error
}

const agentColumns = `user_id, creator_user_id,
	token_hash, token_prefix, secret_key,
	webhook_url, delivery_mode,
	mini_app_enabled, mini_app_url, mini_app_allowed_origins, mini_app_permissions,
	visibility, ip_whitelist, commands, status, is_system_agent,
	deleted_at, created_at, updated_at`

// qualifiedAgentColumns returns agentColumns with a table alias prefix
// for use in JOIN queries.
func qualifiedAgentColumns(alias string) string {
	return alias + `.user_id, ` + alias + `.creator_user_id,
	` + alias + `.token_hash, ` + alias + `.token_prefix, ` + alias + `.secret_key,
	` + alias + `.webhook_url, ` + alias + `.delivery_mode,
	` + alias + `.mini_app_enabled, ` + alias + `.mini_app_url, ` + alias + `.mini_app_allowed_origins, ` + alias + `.mini_app_permissions,
	` + alias + `.visibility, ` + alias + `.ip_whitelist, ` + alias + `.commands, ` + alias + `.status, ` + alias + `.is_system_agent,
	` + alias + `.deleted_at, ` + alias + `.created_at, ` + alias + `.updated_at`
}

// PGRepo implements Repository using PostgreSQL.
type PGRepo struct {
	pool *pgxpool.Pool
}

var _ Repository = (*PGRepo)(nil)

func NewPGRepo(pool *pgxpool.Pool) *PGRepo {
	return &PGRepo{pool: pool}
}

func (r *PGRepo) FindByUserID(ctx context.Context, userID int32) (*model.AgentProfile, error) {
	return r.scanAgent(ctx, `SELECT `+agentColumns+` FROM agent_profiles WHERE user_id = $1`, userID)
}

func (r *PGRepo) FindByTokenHash(ctx context.Context, tokenHash string) (*model.AgentProfile, error) {
	return r.scanAgent(ctx, `SELECT `+agentColumns+` FROM agent_profiles WHERE token_hash = $1`, tokenHash)
}

func (r *PGRepo) ListFeatured(ctx context.Context, limit int) ([]*model.AgentProfile, error) {
	if limit <= 0 {
		limit = 20
	}
	return r.queryAgents(ctx, `SELECT `+agentColumns+` FROM agent_profiles
		WHERE status = $1 AND visibility = $2
		ORDER BY RANDOM() LIMIT $3`,
		sharedv1.AgentStatus_AGENT_STATUS_ACTIVE,
		sharedv1.AgentVisibility_AGENT_VISIBILITY_PUBLIC,
		limit,
	)
}

func (r *PGRepo) UpdateProfile(ctx context.Context, userID int32, name, avatarURL *string, visibility *sharedv1.AgentVisibility, ipWhitelist []string) error {
	now := time.Now().UnixMilli()

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	// Update users table fields (agent name = user nickname, agent avatar = user avatar).
	if name != nil || avatarURL != nil {
		_, err = tx.Exec(ctx, `
			UPDATE users SET
				nickname = COALESCE($1, nickname),
				avatar_url = COALESCE($2, avatar_url),
				updated_at = $3
			WHERE id = $4`,
			name, avatarURL, now, userID,
		)
		if err != nil {
			return fmt.Errorf("update agent user fields: %w", err)
		}
	}

	// Update agent_profiles table fields.
	_, err = tx.Exec(ctx, `
		UPDATE agent_profiles SET
			visibility = COALESCE($1, visibility),
			ip_whitelist = COALESCE($2, ip_whitelist),
			updated_at = $3
		WHERE user_id = $4`,
		visibility, ipWhitelist, now, userID,
	)
	if err != nil {
		return fmt.Errorf("update agent profile: %w", err)
	}

	return tx.Commit(ctx)
}

func (r *PGRepo) UpdateStatus(ctx context.Context, userID int32, status sharedv1.AgentStatus) error {
	now := time.Now().UnixMilli()
	var deletedAt int64
	if status == sharedv1.AgentStatus_AGENT_STATUS_DELETED {
		deletedAt = now
	}
	_, err := r.pool.Exec(ctx, `
		UPDATE agent_profiles SET status = $1, deleted_at = $2, updated_at = $3
		WHERE user_id = $4`,
		status, deletedAt, now, userID,
	)
	return err
}

func (r *PGRepo) UpdateTokenHash(ctx context.Context, userID int32, tokenHash, tokenPrefix string) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE agent_profiles SET token_hash = $1, token_prefix = $2, updated_at = $3
		WHERE user_id = $4`,
		tokenHash, tokenPrefix, time.Now().UnixMilli(), userID,
	)
	return err
}

func (r *PGRepo) UpdateWebhook(ctx context.Context, userID int32, url string) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE agent_profiles SET webhook_url = $1, updated_at = $2
		WHERE user_id = $3`,
		url, time.Now().UnixMilli(), userID,
	)
	return err
}

func (r *PGRepo) ClearWebhook(ctx context.Context, userID int32) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE agent_profiles SET webhook_url = '', updated_at = $1
		WHERE user_id = $2`,
		time.Now().UnixMilli(), userID,
	)
	return err
}

// GetWebhookConfig returns the webhook URL and secret for an agent.
// Returns empty strings if the agent has no webhook configured.
func (r *PGRepo) GetWebhookConfig(ctx context.Context, agentUserID int32) (string, string, error) {
	a, err := r.FindByUserID(ctx, agentUserID)
	if err != nil {
		return "", "", err
	}
	if a == nil {
		return "", "", nil
	}
	return a.WebhookURL, a.SecretKey, nil
}

// GetDeliveryMode returns the delivery mode for an agent.
func (r *PGRepo) GetDeliveryMode(ctx context.Context, agentUserID int32) (sharedv1.AgentDeliveryMode, error) {
	a, err := r.FindByUserID(ctx, agentUserID)
	if err != nil {
		return 0, err
	}
	if a == nil {
		return sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBHOOK, nil
	}
	return a.DeliveryMode, nil
}

func (r *PGRepo) UpdateCommands(ctx context.Context, userID int32, commands []byte) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE agent_profiles SET commands = $1, updated_at = $2
		WHERE user_id = $3`,
		commands, time.Now().UnixMilli(), userID,
	)
	return err
}

// UpdateDeliveryMode sets the delivery mode for an agent.
func (r *PGRepo) UpdateDeliveryMode(ctx context.Context, userID int32, mode sharedv1.AgentDeliveryMode) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE agent_profiles SET delivery_mode = $1, updated_at = $2
		WHERE user_id = $3`,
		mode, time.Now().UnixMilli(), userID,
	)
	return err
}

// UpdateMiniApp updates the Mini App configuration for an agent.
func (r *PGRepo) UpdateMiniApp(ctx context.Context, userID int32, enabled bool, url string, allowedOrigins []string, permissions int16) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE agent_profiles SET
			mini_app_enabled = $1, mini_app_url = $2,
			mini_app_allowed_origins = $3, mini_app_permissions = $4,
			updated_at = $5
		WHERE user_id = $6`,
		enabled, url, allowedOrigins, permissions, time.Now().UnixMilli(), userID,
	)
	return err
}

// UpdateSecretKey replaces the secret key for an agent.
func (r *PGRepo) UpdateSecretKey(ctx context.Context, userID int32, secretKey string) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE agent_profiles SET secret_key = $1, updated_at = $2
		WHERE user_id = $3`,
		secretKey, time.Now().UnixMilli(), userID,
	)
	return err
}

// ── internals ──

func (r *PGRepo) scanAgent(ctx context.Context, query string, args ...any) (*model.AgentProfile, error) {
	a, err := scanAgentRow(r.pool.QueryRow(ctx, query, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return a, err
}

func (r *PGRepo) queryAgents(ctx context.Context, query string, args ...any) ([]*model.AgentProfile, error) {
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query agents: %w", err)
	}
	defer rows.Close()

	var agents []*model.AgentProfile
	for rows.Next() {
		a, err := scanAgentRow(rows)
		if err != nil {
			return nil, err
		}
		agents = append(agents, a)
	}
	return agents, rows.Err()
}

func scanAgentRow(row pgx.Row) (*model.AgentProfile, error) {
	var a model.AgentProfile
	err := row.Scan(
		&a.UserID, &a.CreatorUserID,
		&a.TokenHash, &a.TokenPrefix, &a.SecretKey,
		&a.WebhookURL, &a.DeliveryMode,
		&a.MiniAppEnabled, &a.MiniAppURL, &a.MiniAppAllowedOrigins, &a.MiniAppPermissions,
		&a.Visibility, &a.IPWhitelist, &a.Commands, &a.Status, &a.IsSystemAgent,
		&a.DeletedAt, &a.CreatedAt, &a.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("scan agent: %w", err)
	}
	return &a, nil
}

// FindAgentByUserID implements contact.AgentChecker.
func (r *PGRepo) FindAgentByUserID(ctx context.Context, userID int32) (*model.AgentProfile, error) {
	return r.FindByUserID(ctx, userID)
}

// FindByUsername looks up an agent by the associated user's username.
func (r *PGRepo) FindByUsername(ctx context.Context, username string) (*model.AgentProfile, error) {
	return r.scanAgent(ctx, `SELECT `+qualifiedAgentColumns("a")+`
		FROM agent_profiles a JOIN users u ON u.id = a.user_id
		WHERE u.username = $1`, username)
}

// ListByCreator returns all agents created by a given user.
func (r *PGRepo) ListByCreator(ctx context.Context, creatorUserID int32) ([]*model.AgentProfile, error) {
	return r.queryAgents(ctx, `SELECT `+agentColumns+`
		FROM agent_profiles WHERE creator_user_id = $1
		ORDER BY created_at DESC`, creatorUserID)
}

// CreateWithUser atomically creates a user and agent_profile in a single transaction.
func (r *PGRepo) CreateWithUser(ctx context.Context, u *model.User, creatorUserID int32, tokenHash, tokenPrefix, secretKey string, isSystem bool) (int32, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	now := time.Now().UnixMilli()
	nickname := u.Nickname
	if nickname == "" {
		nickname = u.Username
	}

	var userID int32
	err = tx.QueryRow(ctx, `
		INSERT INTO users (username, phone, email, password_hash, nickname,
			avatar_url, signature, username_changed_at, account_type,
			created_at, updated_at)
		VALUES ($1, NULLIF($2,''), NULLIF($3,''), NULLIF($4,''), $5,
			$6, $7, $8, $9, $10, $11)
		RETURNING id`,
		u.Username, u.Phone, u.Email, u.PasswordHash, nickname,
		u.AvatarURL, u.Signature, u.UsernameChangedAt, u.AccountType,
		u.CreatedAt, u.UpdatedAt,
	).Scan(&userID)
	if err != nil {
		return 0, fmt.Errorf("insert agent user: %w", err)
	}

	// System agents are self-owned: creator_user_id = user_id.
	creator := creatorUserID
	visibility := sharedv1.AgentVisibility_AGENT_VISIBILITY_PRIVATE
	if isSystem {
		creator = userID
		visibility = sharedv1.AgentVisibility_AGENT_VISIBILITY_PUBLIC
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO agent_profiles (user_id, creator_user_id, token_hash, token_prefix,
			secret_key, delivery_mode, visibility, status, is_system_agent, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $10)`,
		userID, creator, tokenHash, tokenPrefix, secretKey,
		sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBHOOK,
		visibility,
		sharedv1.AgentStatus_AGENT_STATUS_ACTIVE, isSystem, now,
	)
	if err != nil {
		return 0, fmt.Errorf("insert agent profile: %w", err)
	}

	if err = tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit tx: %w", err)
	}
	u.ID = userID
	u.Nickname = nickname
	return userID, nil
}
