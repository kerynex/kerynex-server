package model

import (
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"google.golang.org/protobuf/proto"
)

// AgentProfile represents a row in the agent_profiles table.
type AgentProfile struct {
	// Identity
	UserID        int32 `db:"user_id"`
	CreatorUserID int32 `db:"creator_user_id"`
	// Auth
	TokenHash   string `db:"token_hash"`
	TokenPrefix string `db:"token_prefix"`
	SecretKey   string `db:"secret_key"`
	// Delivery
	WebhookURL   string                     `db:"webhook_url"`
	DeliveryMode sharedv1.AgentDeliveryMode `db:"delivery_mode"`
	// Mini App
	MiniAppEnabled        bool     `db:"mini_app_enabled"`
	MiniAppURL            string   `db:"mini_app_url"`
	MiniAppAllowedOrigins []string `db:"mini_app_allowed_origins"`
	MiniAppPermissions    int16    `db:"mini_app_permissions"`
	// Profile
	Visibility    sharedv1.AgentVisibility `db:"visibility"`
	IPWhitelist   []string                 `db:"ip_whitelist"`
	Commands      []byte                   `db:"commands"` // protobuf-encoded AgentCommandList
	Status        sharedv1.AgentStatus     `db:"status"`
	IsSystemAgent bool                     `db:"is_system_agent"`
	// Timestamps
	DeletedAt int64 `db:"deleted_at"` // Unix ms; 0 = not deleted
	CreatedAt int64 `db:"created_at"` // Unix ms
	UpdatedAt int64 `db:"updated_at"` // Unix ms
}

// ToAgentProfile converts an AgentProfile to the shared proto
// AgentProfile (developer self-view).
func (a *AgentProfile) ToAgentProfile(u *User, commands []*sharedv1.AgentCommandInfo) *sharedv1.AgentProfile {
	var skPrefix string
	if len(a.SecretKey) >= 8 {
		skPrefix = a.SecretKey[:8] + "..."
	}
	return &sharedv1.AgentProfile{
		User:                  u.ToUserInfo(),
		Status:                a.Status,
		Visibility:            a.Visibility,
		IpWhitelist:           a.IPWhitelist,
		Commands:              commands,
		TokenPrefix:           a.TokenPrefix,
		IsSystemAgent:         a.IsSystemAgent,
		CreatedAt:             a.CreatedAt,
		UpdatedAt:             a.UpdatedAt,
		DeliveryMode:          a.DeliveryMode,
		SecretKeyPrefix:       skPrefix,
		MiniAppEnabled:        a.MiniAppEnabled,
		MiniAppUrl:            a.MiniAppURL,
		MiniAppAllowedOrigins: a.MiniAppAllowedOrigins,
		MiniAppPermissions:    int32(a.MiniAppPermissions),
	}
}

// ParseCommands deserializes the protobuf-encoded commands field.
func (a *AgentProfile) ParseCommands() []*sharedv1.AgentCommandInfo {
	if len(a.Commands) == 0 {
		return nil
	}
	var list sharedv1.AgentCommandList
	if err := proto.Unmarshal(a.Commands, &list); err != nil {
		return nil
	}
	return list.Items
}

// ToAgentInfo converts an AgentProfile + User + creator UserInfo into
// the shared proto AgentInfo (public profile page view).
func (a *AgentProfile) ToAgentInfo(u *User, creator *sharedv1.UserInfo) *sharedv1.AgentInfo {
	return &sharedv1.AgentInfo{
		User:               u.ToUserInfo(),
		Creator:            creator,
		Status:             a.Status,
		Visibility:         a.Visibility,
		IsSystemAgent:      a.IsSystemAgent,
		Commands:           a.ParseCommands(),
		MiniAppEnabled:     a.MiniAppEnabled,
		MiniAppUrl:         a.MiniAppURL,
		MiniAppPermissions: int32(a.MiniAppPermissions),
		CreatedAt:          a.CreatedAt,
	}
}
