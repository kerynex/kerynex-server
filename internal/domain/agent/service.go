package agent

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/kerynex/kerynex-x/kxlog"
	"github.com/kerynex/kerynex-x/kxutil"

	"github.com/kerynex/kerynex-server/internal/domain/user"
	"github.com/kerynex/kerynex-server/internal/infra"
	"github.com/kerynex/kerynex-server/internal/model"
	natsv1 "github.com/kerynex/kerynex-server/pkg/proto/interservice/nats/v1"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

const agentTokenPrefix = "kxa_"

// AgentRootUsername is the well-known username for the system AgentRoot account.
const AgentRootUsername = "agentroot"

// GroupMemberRemover removes an agent from all groups.
type GroupMemberRemover interface {
	RemoveUserFromAllGroups(ctx context.Context, userID int32) error
}

// TokenCacheClearer clears the Redis cache for an agent token hash.
type TokenCacheClearer interface {
	ClearCache(ctx context.Context, tokenHash string)
}

// ContactAdder creates bidirectional contact relationships.
type ContactAdder interface {
	AddContact(ctx context.Context, userID, targetUserID int32) error
}

// ContactLister lists contact user IDs for event fan-out.
type ContactLister interface {
	ListContactUserIDs(ctx context.Context, userID int32) ([]int32, error)
}

// ContactChecker checks whether a contact relationship exists.
type ContactChecker interface {
	FindContact(ctx context.Context, userID, contactUserID int32) (*model.Contact, error)
}

// GroupMemberChecker checks group membership.
type GroupMemberChecker interface {
	FindMember(ctx context.Context, groupID, userID int32) (*model.GroupMember, error)
}

// Service implements agent business logic.
type Service struct {
	agents            Repository
	users             user.Repository
	groups            GroupMemberRemover
	contacts          ContactAdder
	contactIDs        ContactLister
	contactChecker    ContactChecker
	groupMembers      GroupMemberChecker
	tokenCache        TokenCacheClearer
	pub               *infra.Publisher
	rdb               redis.UniversalClient
	bg                *infra.BackgroundGroup
	skipURLValidation bool
}

// NewService creates a new agent service.
func NewService(agents Repository, users user.Repository, groups GroupMemberRemover, contacts ContactAdder, contactIDs ContactLister, contactChecker ContactChecker, groupMembers GroupMemberChecker, tokenCache TokenCacheClearer, pub *infra.Publisher, rdb redis.UniversalClient, bg *infra.BackgroundGroup, skipURLValidation bool) *Service {
	return &Service{agents: agents, users: users, groups: groups, contacts: contacts, contactIDs: contactIDs, contactChecker: contactChecker, groupMembers: groupMembers, tokenCache: tokenCache, pub: pub, rdb: rdb, bg: bg, skipURLValidation: skipURLValidation}
}

func (s *Service) GetAgent(ctx context.Context, agentUserID int32) (*model.AgentProfile, *model.User, error) {
	a, err := s.requireAgent(ctx, agentUserID)
	if err != nil {
		return nil, nil, err
	}
	u, err := s.users.FindByID(ctx, agentUserID)
	if err != nil {
		return nil, nil, err
	}
	return a, u, nil
}

func (s *Service) GetAgentDetail(ctx context.Context, agentUserID int32) (*model.AgentProfile, *model.User, error) {
	a, u, err := s.GetAgent(ctx, agentUserID)
	if err != nil {
		return nil, nil, err
	}
	if a.Status == sharedv1.AgentStatus_AGENT_STATUS_DELETED {
		return nil, nil, kxerr.ErrAgentNotFound
	}
	return a, u, nil
}

func (s *Service) ListFeatured(ctx context.Context, limit int) ([]*model.AgentProfile, error) {
	if limit <= 0 {
		limit = 20
	}
	return s.agents.ListFeatured(ctx, limit)
}

func (s *Service) UpdateAgent(ctx context.Context, agentUserID int32, name, avatarURL *string, visibility *sharedv1.AgentVisibility, ipWhitelist []string, commands []*sharedv1.AgentCommandInfo, hasCommands bool) error {
	if _, err := s.requireAlive(ctx, agentUserID); err != nil {
		return err
	}
	if err := s.agents.UpdateProfile(ctx, agentUserID, name, avatarURL, visibility, ipWhitelist); err != nil {
		return err
	}
	if hasCommands {
		return s.setCommands(ctx, agentUserID, commands)
	}
	return nil
}

func (s *Service) DeleteAgent(ctx context.Context, agentUserID int32) error {
	a, err := s.requireAlive(ctx, agentUserID)
	if err != nil {
		return err
	}

	if err := s.agents.UpdateStatus(ctx, agentUserID, sharedv1.AgentStatus_AGENT_STATUS_DELETED); err != nil {
		return err
	}

	s.tokenCache.ClearCache(ctx, a.TokenHash)

	if e := s.groups.RemoveUserFromAllGroups(ctx, agentUserID); e != nil {
		kxlog.Warn("failed to remove agent from groups on delete", zap.Int32("agent_user_id", agentUserID), zap.Error(e))
	}

	// Fan-out agent status change to contacts.
	s.bg.Go(func(ctx context.Context) {
		s.fanOutAgentStatusChanged(ctx, agentUserID, sharedv1.AgentStatus_AGENT_STATUS_DELETED)
	})

	return nil
}

func (s *Service) RevokeToken(ctx context.Context, agentUserID int32) (string, error) {
	a, err := s.requireAgent(ctx, agentUserID)
	if err != nil {
		return "", err
	}
	oldHash := a.TokenHash

	token, hash, err := generateAgentToken()
	if err != nil {
		return "", err
	}
	prefix := token[:len(agentTokenPrefix)+4]
	if err = s.agents.UpdateTokenHash(ctx, agentUserID, hash, prefix); err != nil {
		return "", err
	}

	if oldHash != "" {
		s.tokenCache.ClearCache(ctx, oldHash)
	}
	return token, nil
}

// DeliveryConfig is a sum type for the three delivery configuration modes.
// Exactly one field must be non-nil.
type DeliveryConfig struct {
	Webhook   *WebhookConfig
	Websocket *WebSocketConfig
	None      *NoDeliveryConfig
}

// WebhookConfig holds webhook delivery configuration.
type WebhookConfig struct {
	URL string
}

// WebSocketConfig holds websocket delivery configuration.
type WebSocketConfig struct{}

// NoDeliveryConfig disables event delivery.
type NoDeliveryConfig struct{}

// SetDeliveryConfig configures the agent's event delivery mode.
func (s *Service) SetDeliveryConfig(ctx context.Context, agentUserID int32, cfg DeliveryConfig) (string, error) {
	switch {
	case cfg.Webhook != nil:
		return s.setWebhook(ctx, agentUserID, cfg.Webhook.URL)
	case cfg.Websocket != nil:
		return "", s.enableWebSocket(ctx, agentUserID)
	case cfg.None != nil:
		return "", s.disableDelivery(ctx, agentUserID)
	default:
		return "", kxerr.ErrInvalidDeliveryConfig
	}
}

func (s *Service) setWebhook(ctx context.Context, agentUserID int32, webhookURL string) (string, error) {
	if !s.skipURLValidation {
		if err := verifyWebhookURL(webhookURL); err != nil {
			return "", kxerr.ErrWebhookVerificationFailed
		}
	}

	a, err := s.requireAlive(ctx, agentUserID)
	if err != nil {
		return "", err
	}

	if err = s.agents.UpdateWebhook(ctx, agentUserID, webhookURL); err != nil {
		return "", err
	}
	if err = s.agents.UpdateDeliveryMode(ctx, agentUserID, sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBHOOK); err != nil {
		return "", err
	}
	s.clearAgentConfigCache(ctx, agentUserID, a.TokenHash)
	return "", nil
}

func (s *Service) enableWebSocket(ctx context.Context, agentUserID int32) error {
	a, err := s.requireAlive(ctx, agentUserID)
	if err != nil {
		return err
	}
	if a.DeliveryMode == sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBSOCKET {
		return nil // idempotent
	}
	if err := s.agents.ClearWebhook(ctx, agentUserID); err != nil {
		return err
	}
	if err := s.agents.UpdateDeliveryMode(ctx, agentUserID, sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBSOCKET); err != nil {
		return err
	}
	s.clearAgentConfigCache(ctx, agentUserID, a.TokenHash)
	return nil
}

func (s *Service) disableDelivery(ctx context.Context, agentUserID int32) error {
	a, err := s.requireAlive(ctx, agentUserID)
	if err != nil {
		return err
	}
	if err := s.agents.ClearWebhook(ctx, agentUserID); err != nil {
		return err
	}
	if a.DeliveryMode != sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBHOOK {
		if err := s.agents.UpdateDeliveryMode(ctx, agentUserID, sharedv1.AgentDeliveryMode_AGENT_DELIVERY_MODE_WEBHOOK); err != nil {
			return err
		}
	}
	s.clearAgentConfigCache(ctx, agentUserID, a.TokenHash)
	s.rdb.Del(ctx, fmt.Sprintf("agent_conn:%d", agentUserID))
	return nil
}

// clearAgentConfigCache clears both agent config and token caches.
func (s *Service) clearAgentConfigCache(ctx context.Context, agentUserID int32, tokenHash string) {
	s.rdb.Del(ctx, fmt.Sprintf("agent_cfg:%d", agentUserID))
	if tokenHash != "" {
		s.tokenCache.ClearCache(ctx, tokenHash)
	}
}

func (s *Service) setCommands(ctx context.Context, agentUserID int32, commands []*sharedv1.AgentCommandInfo) error {
	data, err := proto.Marshal(&sharedv1.AgentCommandList{Items: commands})
	if err != nil {
		return fmt.Errorf("marshal commands: %w", err)
	}
	return s.agents.UpdateCommands(ctx, agentUserID, data)
}

// ── Platform operations (called by AgentRoot via gRPC) ──

// CreateAgent creates a new agent on behalf of a developer.
func (s *Service) CreateAgent(ctx context.Context, actingUserID int32, username, name, description string) (agentUserID int32, token, secretKey string, err error) {
	if user.IsReservedUsername(username) {
		return 0, "", "", kxerr.ErrUsernameReserved
	}

	tok, hash, err := generateAgentToken()
	if err != nil {
		return 0, "", "", err
	}
	prefix := tok[:len(agentTokenPrefix)+4]

	secretKey, err = generateSecretKey()
	if err != nil {
		return 0, "", "", err
	}

	// Step 1: Create user + agent_profile atomically.
	now := time.Now().UnixMilli()
	u := &model.User{
		Username:    username,
		Nickname:    name,
		Signature:   description,
		AccountType: sharedv1.AccountType_ACCOUNT_TYPE_AGENT,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	agentUserID, err = s.agents.CreateWithUser(ctx, u, actingUserID, hash, prefix, secretKey, false)
	if err != nil {
		return 0, "", "", err
	}

	// Step 2: Establish contact relationship (outside transaction, best-effort).
	if e := s.contacts.AddContact(ctx, actingUserID, agentUserID); e != nil {
		kxlog.Warn("failed to create contact for new agent", zap.Int32("agent_user_id", agentUserID), zap.Error(e))
	}

	return agentUserID, tok, secretKey, nil
}

// ListMyAgents returns all agents created by a user.
func (s *Service) ListMyAgents(ctx context.Context, creatorUserID int32) ([]*model.AgentProfile, error) {
	return s.agents.ListByCreator(ctx, creatorUserID)
}

// RegenerateTokenByUsername regenerates the token for an agent identified
// by username, verifying the caller is the creator.
func (s *Service) RegenerateTokenByUsername(ctx context.Context, actingUserID int32, agentUsername string) (string, error) {
	a, err := s.requireAgentByUsername(ctx, actingUserID, agentUsername)
	if err != nil {
		return "", err
	}
	return s.RevokeToken(ctx, a.UserID)
}

// SetDeliveryConfigByUsername configures delivery mode for an agent by username.
func (s *Service) SetDeliveryConfigByUsername(ctx context.Context, actingUserID int32, agentUsername string, cfg DeliveryConfig) (string, error) {
	a, err := s.requireAgentByUsername(ctx, actingUserID, agentUsername)
	if err != nil {
		return "", err
	}
	return s.SetDeliveryConfig(ctx, a.UserID, cfg)
}

// SetCommandsByUsername registers commands for an agent by username.
func (s *Service) SetCommandsByUsername(ctx context.Context, actingUserID int32, agentUsername string, commands []*sharedv1.AgentCommandInfo) error {
	a, err := s.requireAgentByUsername(ctx, actingUserID, agentUsername)
	if err != nil {
		return err
	}
	return s.setCommands(ctx, a.UserID, commands)
}

// GetAgentByUsername returns agent profile and user info by username.
func (s *Service) GetAgentByUsername(ctx context.Context, actingUserID int32, agentUsername string) (*model.AgentProfile, *model.User, error) {
	a, err := s.requireAgentByUsername(ctx, actingUserID, agentUsername)
	if err != nil {
		return nil, nil, err
	}
	u, err := s.users.FindByID(ctx, a.UserID)
	if err != nil {
		return nil, nil, err
	}
	return a, u, nil
}

// UpdateAgentByUsername updates agent profile fields by username.
func (s *Service) UpdateAgentByUsername(ctx context.Context, actingUserID int32, agentUsername string, name *string, visibility *sharedv1.AgentVisibility, ipWhitelist []string) error {
	a, err := s.requireAgentByUsername(ctx, actingUserID, agentUsername)
	if err != nil {
		return err
	}
	return s.agents.UpdateProfile(ctx, a.UserID, name, nil, visibility, ipWhitelist)
}

// DeleteAgentByUsername permanently deletes an agent by username.
func (s *Service) DeleteAgentByUsername(ctx context.Context, actingUserID int32, agentUsername string) error {
	a, err := s.requireAgentByUsername(ctx, actingUserID, agentUsername)
	if err != nil {
		return err
	}
	return s.DeleteAgent(ctx, a.UserID)
}

// InitAgentRoot initializes or re-initializes the system AgentRoot account.
func (s *Service) InitAgentRoot(ctx context.Context) (agentUserID int32, token, secretKey string, created bool, err error) {
	existing, err := s.agents.FindByUsername(ctx, AgentRootUsername)
	if err != nil {
		return 0, "", "", false, err
	}

	tok, hash, err := generateAgentToken()
	if err != nil {
		return 0, "", "", false, err
	}
	prefix := tok[:len(agentTokenPrefix)+4]

	if existing != nil {
		if err = s.agents.UpdateTokenHash(ctx, existing.UserID, hash, prefix); err != nil {
			return 0, "", "", false, err
		}
		if existing.TokenHash != "" {
			s.tokenCache.ClearCache(ctx, existing.TokenHash)
		}
		sk := existing.SecretKey
		return existing.UserID, tok, sk, false, nil
	}

	// Create AgentRoot user + profile atomically.
	sk, err := generateSecretKey()
	if err != nil {
		return 0, "", "", false, err
	}

	now := time.Now().UnixMilli()
	u := &model.User{
		Username:    AgentRootUsername,
		Nickname:    "AgentRoot",
		AccountType: sharedv1.AccountType_ACCOUNT_TYPE_AGENT,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	agentUserID, err = s.agents.CreateWithUser(ctx, u, 0, hash, prefix, sk, true)
	if err != nil {
		return 0, "", "", false, err
	}

	return agentUserID, tok, sk, true, nil
}

// requireAgentByUsername loads an agent by username and verifies the
// caller is the creator.
func (s *Service) requireAgentByUsername(ctx context.Context, actingUserID int32, agentUsername string) (*model.AgentProfile, error) {
	a, err := s.agents.FindByUsername(ctx, agentUsername)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, kxerr.ErrAgentNotFound
	}
	// actingUserID == 0 means system/admin operation (interservice only).
	if actingUserID != 0 && a.CreatorUserID != actingUserID {
		return nil, kxerr.ErrNotAgentCreator
	}
	return a, nil
}

// RegenerateSecretKey generates a new secret key for an agent, replacing the old one.
func (s *Service) RegenerateSecretKey(ctx context.Context, agentUserID int32) (string, error) {
	if _, err := s.requireAlive(ctx, agentUserID); err != nil {
		return "", err
	}
	secretKey, err := generateSecretKey()
	if err != nil {
		return "", err
	}
	if err = s.agents.UpdateSecretKey(ctx, agentUserID, secretKey); err != nil {
		return "", err
	}
	s.clearAgentConfigCache(ctx, agentUserID, "")
	return secretKey, nil
}

// SetMiniApp configures the Mini App settings for an agent.
func (s *Service) SetMiniApp(ctx context.Context, agentUserID int32, enabled bool, miniAppURL string, allowedOrigins []string, permissions int16) error {
	if _, err := s.requireAlive(ctx, agentUserID); err != nil {
		return err
	}
	if enabled && miniAppURL != "" {
		if !s.skipURLValidation {
			if err := verifyWebhookURL(miniAppURL); err != nil {
				return kxerr.ErrInvalidMiniAppURL
			}
		}
	}
	// Normalize nil to empty slice to avoid SQL NULL on NOT NULL column.
	if allowedOrigins == nil {
		allowedOrigins = []string{}
	}
	return s.agents.UpdateMiniApp(ctx, agentUserID, enabled, miniAppURL, allowedOrigins, permissions)
}

// GetMiniAppLaunchData generates signed initData for launching a Mini App.
func (s *Service) GetMiniAppLaunchData(ctx context.Context, userID int32, agentUserID int32, conversationID int64, startParam, platform string) (string, string, error) {
	// 1. Load Agent Profile.
	a, err := s.requireAlive(ctx, agentUserID)
	if err != nil {
		return "", "", err
	}

	// 2. Check Mini App is enabled.
	if !a.MiniAppEnabled || a.MiniAppURL == "" {
		return "", "", kxerr.ErrMiniAppNotEnabled
	}

	// 3. Verify user access (contact relationship or group member).
	convType := model.ConversationType(conversationID)
	if convType == sharedv1.ConversationType_CONVERSATION_TYPE_PRIVATE {
		// 4a. Private conversation: verify conversation_id matches deterministic encoding.
		expectedConvID := model.PrivateConversationID(userID, agentUserID)
		if conversationID != expectedConvID {
			return "", "", kxerr.ErrMiniAppAccessDenied
		}
		// Verify contact relationship exists.
		c, err := s.contactChecker.FindContact(ctx, userID, agentUserID)
		if err != nil {
			return "", "", err
		}
		if c == nil {
			return "", "", kxerr.ErrMiniAppAccessDenied
		}
	} else {
		// 4b. Group conversation: verify both user and agent are members.
		groupID := int32(conversationID) //nolint:gosec
		userMember, err := s.groupMembers.FindMember(ctx, groupID, userID)
		if err != nil {
			return "", "", err
		}
		if userMember == nil {
			return "", "", kxerr.ErrMiniAppAccessDenied
		}
		agentMember, err := s.groupMembers.FindMember(ctx, groupID, agentUserID)
		if err != nil {
			return "", "", err
		}
		if agentMember == nil {
			return "", "", kxerr.ErrMiniAppAccessDenied
		}
	}

	// 5. Load user info for initData.
	u, err := s.users.FindByID(ctx, userID)
	if err != nil {
		return "", "", err
	}
	if u == nil {
		return "", "", kxerr.ErrMiniAppAccessDenied
	}

	// 6. Build initData params.
	v := url.Values{}
	v.Set("user", marshalInitDataUser(u))
	v.Set("agent_user_id", fmt.Sprintf("%d", agentUserID))
	v.Set("conversation_id", fmt.Sprintf("%d", conversationID))
	v.Set("start_param", startParam)
	v.Set("auth_date", fmt.Sprintf("%d", time.Now().Unix()))
	v.Set("platform", platform)

	// 7. Sign and encode.
	hash := kxutil.InitDataSign(a.SecretKey, v)
	v.Set("hash", hash)
	return v.Encode(), a.MiniAppURL, nil
}

// ── Developer management (user_only) ──

// requireAgentByUserID loads an agent profile by user ID and verifies
// the caller is the creator. Used by all developer management RPCs.
func (s *Service) requireAgentByUserID(ctx context.Context, actingUserID, agentUserID int32) (*model.AgentProfile, error) {
	a, err := s.requireAlive(ctx, agentUserID)
	if err != nil {
		return nil, err
	}
	if a.CreatorUserID != actingUserID {
		return nil, kxerr.ErrNotAgentCreator
	}
	return a, nil
}

// GetMyAgent returns the full AgentProfile and User for an agent owned by actingUserID.
func (s *Service) GetMyAgent(ctx context.Context, actingUserID, agentUserID int32) (*model.AgentProfile, *model.User, error) {
	a, err := s.requireAgentByUserID(ctx, actingUserID, agentUserID)
	if err != nil {
		return nil, nil, err
	}
	u, err := s.users.FindByID(ctx, agentUserID)
	if err != nil {
		return nil, nil, err
	}
	return a, u, nil
}

// UpdateMyAgent updates agent profile fields for an agent owned by actingUserID.
// Only provided (non-nil) fields are updated.
func (s *Service) UpdateMyAgent(ctx context.Context, actingUserID, agentUserID int32, name, avatarURL, signature *string, visibility *sharedv1.AgentVisibility, ipWhitelist []string, commands []*sharedv1.AgentCommandInfo, hasCommands bool) error {
	if _, err := s.requireAgentByUserID(ctx, actingUserID, agentUserID); err != nil {
		return err
	}
	// Update agent profile fields (name, avatar, visibility, ip_whitelist).
	if err := s.agents.UpdateProfile(ctx, agentUserID, name, avatarURL, visibility, ipWhitelist); err != nil {
		return err
	}
	// Update signature via user repository (signature is stored in users table).
	if signature != nil {
		if err := s.users.UpdateProfile(ctx, agentUserID, nil, signature, nil); err != nil {
			return err
		}
	}
	// Update commands if provided.
	if hasCommands {
		return s.setCommands(ctx, agentUserID, commands)
	}
	return nil
}

// DeleteMyAgent deletes an agent owned by actingUserID.
func (s *Service) DeleteMyAgent(ctx context.Context, actingUserID, agentUserID int32) error {
	if _, err := s.requireAgentByUserID(ctx, actingUserID, agentUserID); err != nil {
		return err
	}
	return s.DeleteAgent(ctx, agentUserID)
}

// UpdateAgentSelfConfig allows an agent to update its own commands and delivery config.
// No creator check — the caller identity IS the agent.
func (s *Service) UpdateAgentSelfConfig(ctx context.Context, agentUserID int32, commands []*sharedv1.AgentCommandInfo, hasCommands bool, cfg *DeliveryConfig) error {
	if _, err := s.requireAlive(ctx, agentUserID); err != nil {
		return err
	}
	if hasCommands {
		if err := s.setCommands(ctx, agentUserID, commands); err != nil {
			return err
		}
	}
	if cfg != nil {
		if _, err := s.SetDeliveryConfig(ctx, agentUserID, *cfg); err != nil {
			return err
		}
	}
	return nil
}

// RegenerateAgentToken regenerates the token for an agent owned by actingUserID.
func (s *Service) RegenerateAgentToken(ctx context.Context, actingUserID, agentUserID int32) (string, error) {
	if _, err := s.requireAgentByUserID(ctx, actingUserID, agentUserID); err != nil {
		return "", err
	}
	return s.RevokeToken(ctx, agentUserID)
}

// RegenerateAgentSecretKey regenerates the secret key for an agent owned by actingUserID.
func (s *Service) RegenerateAgentSecretKey(ctx context.Context, actingUserID, agentUserID int32) (string, error) {
	if _, err := s.requireAgentByUserID(ctx, actingUserID, agentUserID); err != nil {
		return "", err
	}
	return s.RegenerateSecretKey(ctx, agentUserID)
}

// SetAgentDeliveryConfig configures delivery mode for an agent owned by actingUserID.
func (s *Service) SetAgentDeliveryConfig(ctx context.Context, actingUserID, agentUserID int32, cfg DeliveryConfig) (string, error) {
	if _, err := s.requireAgentByUserID(ctx, actingUserID, agentUserID); err != nil {
		return "", err
	}
	return s.SetDeliveryConfig(ctx, agentUserID, cfg)
}

// SetAgentMiniApp configures Mini App settings for an agent owned by actingUserID.
func (s *Service) SetAgentMiniApp(ctx context.Context, actingUserID, agentUserID int32, enabled bool, miniAppURL string, allowedOrigins []string, permissions int16) error {
	if _, err := s.requireAgentByUserID(ctx, actingUserID, agentUserID); err != nil {
		return err
	}
	return s.SetMiniApp(ctx, agentUserID, enabled, miniAppURL, allowedOrigins, permissions)
}

// ── event fan-out ──

func (s *Service) fanOutAgentStatusChanged(ctx context.Context, agentUserID int32, newStatus sharedv1.AgentStatus) {
	userIDs, err := s.contactIDs.ListContactUserIDs(ctx, agentUserID)
	if err != nil {
		kxlog.Warn("list contacts for agent status change", zap.Int32("agent_user_id", agentUserID), zap.Error(err))
		return
	}
	for _, uid := range userIDs {
		update := &natsv1.UpdateEvent{
			UserId: uid,
			Update: &sharedv1.SnUpdate{Update: &sharedv1.SnUpdate_AgentStatusChanged{
				AgentStatusChanged: &sharedv1.AgentStatusChangedEvent{
					AgentUserId: agentUserID,
					NewStatus:   newStatus,
				},
			}},
		}
		if err := s.pub.PublishUpdate(ctx, uid, update); err != nil {
			kxlog.Warn("publish AgentStatusChangedEvent", zap.Int32("user_id", uid), zap.Error(err))
		}
	}
}

// ── internal helpers ──

// requireAgent loads an agent profile and returns ErrAgentNotFound if missing.
func (s *Service) requireAgent(ctx context.Context, agentUserID int32) (*model.AgentProfile, error) {
	a, err := s.agents.FindByUserID(ctx, agentUserID)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, kxerr.ErrAgentNotFound
	}
	return a, nil
}

// requireAlive loads an agent and rejects deleted agents.
func (s *Service) requireAlive(ctx context.Context, agentUserID int32) (*model.AgentProfile, error) {
	a, err := s.requireAgent(ctx, agentUserID)
	if err != nil {
		return nil, err
	}
	if a.Status == sharedv1.AgentStatus_AGENT_STATUS_DELETED {
		return nil, kxerr.ErrAgentDeleted
	}
	return a, nil
}

// ── token & webhook helpers ──

func generateAgentToken() (token, hash string, err error) {
	raw := make([]byte, 32)
	if _, err = rand.Read(raw); err != nil {
		return "", "", fmt.Errorf("generate agent token: %w", err)
	}
	token = agentTokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
	h := sha256.Sum256([]byte(token))
	hash = fmt.Sprintf("%x", h)
	return token, hash, nil
}

func generateSecretKey() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate secret key: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// verifyWebhookURL validates that the webhook URL uses HTTPS and does
// not point to a private address (SSRF prevention).
func verifyWebhookURL(webhookURL string) error {
	u, err := url.Parse(webhookURL)
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}
	if u.Scheme != "https" {
		return fmt.Errorf("webhook URL must use HTTPS")
	}
	if isPrivateHost(u.Hostname()) {
		return fmt.Errorf("webhook URL must not point to a private address")
	}
	return nil
}

var privateRanges []*net.IPNet

func init() {
	for _, cidr := range []string{
		"10.0.0.0/8",
		"172.16.0.0/12",
		"192.168.0.0/16",
		"127.0.0.0/8",
		"169.254.0.0/16",
		"::1/128",
		"fc00::/7",
		"fe80::/10",
	} {
		_, n, _ := net.ParseCIDR(cidr)
		privateRanges = append(privateRanges, n)
	}
}

func isPrivateIP(ip net.IP) bool {
	for _, n := range privateRanges {
		if n.Contains(ip) {
			return true
		}
	}
	return ip.IsUnspecified()
}

func isPrivateHost(host string) bool {
	lower := strings.ToLower(host)
	if lower == "localhost" || strings.HasSuffix(lower, ".local") {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return isPrivateIP(ip)
}

// ── initData helpers ──

// marshalInitDataUser serializes a User for Mini App initData.
func marshalInitDataUser(u *model.User) string {
	data := map[string]interface{}{
		"user_id":      u.ID,
		"username":     u.Username,
		"nickname":     u.Nickname,
		"avatar_url":   u.AvatarURL,
		"account_type": int32(u.AccountType),
	}
	b, _ := json.Marshal(data)
	return string(b)
}
