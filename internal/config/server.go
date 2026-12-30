package config

import (
	"fmt"
	"net/url"
	"time"

	"github.com/kerynex/kerynex-x/kxconfig"
)

// ServerConfig is the top-level configuration for the Server process.
// Server handles all business logic: API, message persistence,
// conversation management, contacts, groups, agent platform, media,
// and verify code sending.
type ServerConfig struct {
	Listen    kxconfig.ListenConfig `yaml:"listen"`
	Postgres  PostgresConfig        `yaml:"postgres"`
	Storage   StorageConfig         `yaml:"storage" json:"storage"`
	Scylla    ScyllaConfig          `yaml:"scylla"`
	Redis     RedisConfig           `yaml:"redis"`
	NATS      NATSConfig            `yaml:"nats"`
	MinIO     MinIOConfig           `yaml:"minio"`
	Media     MediaConfig           `yaml:"media"`
	GRPC      ServerGRPCConfig      `yaml:"grpc"` // interservice gRPC (mTLS)
	Auth      AuthConfig            `yaml:"auth"`
	Verify    VerifyDeliveryConfig  `yaml:"verify"` // verification code delivery (SMS/email providers)
	RateLimit RateLimitConfig       `yaml:"rate_limit"`
	CORS      kxconfig.CORSConfig   `yaml:"cors"`
	Diff      DiffConfig            `yaml:"diff"` // GetDifference sync parameters
	Log       kxconfig.LogConfig    `yaml:"log"`
	Client    ClientConfig          `yaml:"client"`  // client-facing config (GetClientConfig)
	Group     GroupLimitConfig      `yaml:"group"`   // group size limits
	Webhook   WebhookConfig         `yaml:"webhook"` // webhook validation settings
}

// SetDefaults fills zero-valued fields with sensible defaults.
func (c *ServerConfig) SetDefaults() {
	c.Storage.setDefaults()
	c.Scylla.setDefaults()
	c.Auth.setDefaults()
	c.RateLimit.setDefaults()
	c.Diff.setDefaults()
	c.Group.setDefaults()
}

// Validate checks that all required Server fields are set.
func (c *ServerConfig) Validate() error {
	if c.Postgres.Host == "" {
		return fmt.Errorf("postgres.host is required")
	}
	if err := c.Storage.Validate(c.Scylla); err != nil {
		return err
	}
	if len(c.Redis.Addrs) == 0 {
		return fmt.Errorf("redis.addrs is required")
	}
	if c.NATS.URL == "" {
		return fmt.Errorf("nats.url is required")
	}
	if c.Auth.DevFixedCode != "" && ((c.Verify.Email.Provider != "" && c.Verify.Email.Provider != "log") || (c.Verify.SMS.Provider != "" && c.Verify.SMS.Provider != "log")) {
		return fmt.Errorf("dev_fixed_code is incompatible with external verification providers")
	}
	if c.Media.IsEnabled() {
		if c.Media.Provider != "oss" && c.MinIO.Endpoint == "" {
			return fmt.Errorf("minio.endpoint is required")
		}
		if c.Media.Provider != "oss" && c.MinIO.Bucket == "" {
			return fmt.Errorf("minio.bucket is required")
		}
		if err := c.Media.Validate(); err != nil {
			return err
		}
	}
	if err := c.Client.ReactionSettings().Validate(); err != nil {
		return err
	}
	return nil
}

const (
	MediaPrivateURLModeS3Presigned      = "s3_presigned"
	MediaPrivateURLModeCloudFrontSigned = "cloudfront_signed"
)

type OSSConfig struct {
	Region           string `yaml:"region"`
	Bucket           string `yaml:"bucket"`
	AccessKey        string `yaml:"access_key" json:"-"`
	SecretKey        string `yaml:"secret_key" json:"-"`
	Endpoint         string `yaml:"endpoint"`
	InternalEndpoint string `yaml:"internal_endpoint"`
}

// MediaLimits applies to the active storage backend. Zero disables a limit.
type MediaLimits struct {
	QuotaBytes     int64  `yaml:"quota_bytes"`
	MinFreeBytes   int64  `yaml:"min_free_bytes"`
	DiskPath       string `yaml:"disk_path"`
	LargeTransfers int    `yaml:"large_transfers"`
}

// MediaConfig controls client-facing media URLs independently from object storage.
type MediaConfig struct {
	Limits        MediaLimits           `yaml:"limits"`
	Provider      string                `yaml:"provider"`
	OSS           OSSConfig             `yaml:"oss"`
	Enabled       *bool                 `yaml:"enabled" json:"enabled"`
	PublicBaseURL string                `yaml:"public_base_url" json:"public_base_url"`
	PrivateMode   string                `yaml:"private_url_mode" json:"private_url_mode"`
	S3            MediaS3Config         `yaml:"s3" json:"s3"`
	CloudFront    MediaCloudFrontConfig `yaml:"cloudfront" json:"cloudfront"`
}

// IsEnabled reports whether to register the media service.
func (c MediaConfig) IsEnabled() bool { return c.Enabled == nil || *c.Enabled }

// MediaS3Config controls public PUT and GET signing independently of the storage connection.
type MediaS3Config struct {
	PresignUseSSL   *bool  `yaml:"presign_use_ssl" json:"presign_use_ssl"`
	PresignEndpoint string `yaml:"presign_endpoint" json:"presign_endpoint"`
	ForcePathStyle  *bool  `yaml:"force_path_style" json:"force_path_style"`
}

// ForcePathStyleEnabled reports the configured S3 URL style.
func (c MediaS3Config) ForcePathStyleEnabled(defaultValue bool) bool {
	if c.ForcePathStyle == nil {
		return defaultValue
	}
	return *c.ForcePathStyle
}

// MediaCloudFrontConfig controls CloudFront signed download URLs.
type MediaCloudFrontConfig struct {
	BaseURL       string `yaml:"base_url" json:"base_url"`
	KeyPairID     string `yaml:"key_pair_id" json:"key_pair_id"`
	PrivateKeyPEM string `yaml:"private_key_pem" json:"private_key_pem"`
}

// Validate checks media URL settings that can be validated without storage context.
func (c MediaConfig) Validate() error {
	l := c.Limits
	if l.QuotaBytes < 0 || l.MinFreeBytes < 0 || l.LargeTransfers < 0 || l.LargeTransfers > 128 || (l.MinFreeBytes > 0 && (l.DiskPath == "" || l.DiskPath[0] != '/')) {
		return fmt.Errorf("invalid media limits or local filesystem path")
	}
	switch c.Provider {
	case "oss":
		o := c.OSS
		if o.Region == "" || o.Bucket == "" || o.AccessKey == "" || o.SecretKey == "" || c.PublicBaseURL == "" {
			return fmt.Errorf("OSS requires region, bucket, credentials and public_base_url")
		}
		for _, endpoint := range []string{o.Endpoint, o.InternalEndpoint, c.PublicBaseURL} {
			if endpoint == "" {
				continue
			}
			u, err := url.Parse(endpoint)
			if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
				return fmt.Errorf("invalid HTTPS media endpoint")
			}
		}
		return nil
	case "", "s3", "minio":
		u, err := url.Parse(c.PublicBaseURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("media.public_base_url must be an absolute HTTP(S) URL without credentials, query or fragment")
		}
	default:
		return fmt.Errorf("unsupported media provider")
	}
	switch c.PrivateMode {
	case "", MediaPrivateURLModeS3Presigned, MediaPrivateURLModeCloudFrontSigned:
		return nil
	default:
		return fmt.Errorf("media.private_url_mode must be %q or %q", MediaPrivateURLModeS3Presigned, MediaPrivateURLModeCloudFrontSigned)
	}
}

// WebhookConfig holds webhook-related settings.
type WebhookConfig struct {
	// SkipURLValidation disables HTTPS and private-address checks for
	// webhook URLs. Use only in development/test environments.
	SkipURLValidation bool `yaml:"skip_url_validation"`
}

// ServerGRPCConfig holds the gRPC listener and mTLS settings for
// the interservice endpoint (AgentPlatformService).
type ServerGRPCConfig struct {
	Listen kxconfig.ListenConfig `yaml:"listen"`
	TLS    kxconfig.TLSConfig    `yaml:"tls"`
}

// AuthConfig holds authentication parameters.
type AuthConfig struct {
	AccessTokenTTL  time.Duration `yaml:"access_token_ttl"`  // e.g. "2h"
	RefreshTokenTTL time.Duration `yaml:"refresh_token_ttl"` // e.g. "720h"
	BcryptCost      int           `yaml:"bcrypt_cost"`
	DevFixedCode    string        `yaml:"dev_fixed_code"` // non-empty = use this code instead of random (dev only)
}

func (c *AuthConfig) setDefaults() {
	if c.AccessTokenTTL == 0 {
		c.AccessTokenTTL = 2 * time.Hour
	}
	if c.RefreshTokenTTL == 0 {
		c.RefreshTokenTTL = 30 * 24 * time.Hour
	}
	if c.BcryptCost <= 0 {
		c.BcryptCost = 12
	}
}

// ClientConfig holds values returned by GetClientConfig RPC.
type ClientConfig struct {
	Reactions    *ReactionConfig `yaml:"reactions"`
	GatewayWSURL string          `yaml:"gateway_ws_url"` // e.g. "ws://host:8444/ws"
	Login        *LoginConfig    `yaml:"login"`          // nil = all methods enabled
}

// ReactionConfig controls the shared catalog and per-user selection limit.
type ReactionConfig struct {
	Enabled    bool     `yaml:"enabled"`
	Emojis     []string `yaml:"emojis"`
	MaxPerUser int32    `yaml:"max_per_user"`
}

// Validate bounds catalog size and fan-out payloads.
func (c ReactionConfig) Validate() error {
	if len(c.Emojis) == 0 || len(c.Emojis) > 32 || c.MaxPerUser < 1 || c.MaxPerUser > 8 || int(c.MaxPerUser) > len(c.Emojis) {
		return fmt.Errorf("client.reactions requires 1-32 emojis and a max_per_user of 1-8 within the catalog size")
	}
	seen := make(map[string]bool)
	for _, emoji := range c.Emojis {
		if emoji == "" || len(emoji) > 64 || seen[emoji] {
			return fmt.Errorf("client.reactions.emojis must contain distinct nonempty values of at most 64 bytes")
		}
		seen[emoji] = true
	}
	return nil
}

// ReactionSettings resolves defaults without duplicating catalogs in clients.
func (c ClientConfig) ReactionSettings() ReactionConfig {
	r := ReactionConfig{Enabled: true, Emojis: []string{"👍", "❤️", "😂", "🎉", "😮", "😢", "🙏", "👀"}, MaxPerUser: 3}
	if c.Reactions != nil {
		r.Enabled = c.Reactions.Enabled
		if len(c.Reactions.Emojis) > 0 {
			r.Emojis = c.Reactions.Emojis
		}
		if c.Reactions.MaxPerUser > 0 {
			r.MaxPerUser = c.Reactions.MaxPerUser
		}
	}
	return r
}

// LoginConfig controls which login methods are enabled.
type LoginConfig struct {
	EmailEnabled bool `yaml:"email_enabled"`
	PhoneEnabled bool `yaml:"phone_enabled"`
}

// EmailLoginEnabled reports whether email login is allowed.
func (c *ClientConfig) EmailLoginEnabled() bool {
	return c.Login == nil || c.Login.EmailEnabled
}

// PhoneLoginEnabled reports whether phone login is allowed.
func (c *ClientConfig) PhoneLoginEnabled() bool {
	return c.Login == nil || c.Login.PhoneEnabled
}

// RateLimitConfig holds per-IP rate limiting parameters.
// Rate limiting is enabled by default. Set Disabled=true to turn it off
// (useful for dev/test environments).
type RateLimitConfig struct {
	Disabled    bool          `yaml:"disabled"`
	MaxRequests int           `yaml:"max_requests"`
	Window      time.Duration `yaml:"window"`
}

func (c *RateLimitConfig) setDefaults() {
	if c.MaxRequests <= 0 {
		c.MaxRequests = 200
	}
	if c.Window <= 0 {
		c.Window = time.Minute
	}
}

// GroupLimitConfig holds group size limits.
type GroupLimitConfig struct {
	MaxMembers int32 `yaml:"max_members"` // max members per group (default 200)
	MaxAgents  int32 `yaml:"max_agents"`  // max agents per group (default 10)
	MinMembers int32 `yaml:"min_members"` // min members to create a group (default 3)
}

func (c *GroupLimitConfig) setDefaults() {
	if c.MaxMembers <= 0 {
		c.MaxMembers = 200
	}
	if c.MaxAgents <= 0 {
		c.MaxAgents = 10
	}
	if c.MinMembers <= 0 {
		c.MinMembers = 3
	}
}

// VerifyDeliveryConfig holds configuration for verification code
// delivery providers (SMS and email).
type VerifyDeliveryConfig struct {
	SMS      SMSDeliveryConfig   `yaml:"sms"`
	Email    EmailDeliveryConfig `yaml:"email"`
	Template TemplateConfig      `yaml:"template"`
}

// SMSDeliveryConfig selects and configures the SMS provider.
type SMSDeliveryConfig struct {
	// Provider selects the SMS backend: "log" (default), "twilio".
	Provider string       `yaml:"provider"`
	Twilio   TwilioConfig `yaml:"twilio"`
}

// TwilioConfig holds Twilio SMS credentials.
type TwilioConfig struct {
	AccountSID string `yaml:"account_sid"`
	AuthToken  string `yaml:"auth_token"`
	FromNumber string `yaml:"from_number"`
}

type SMTPConfig struct {
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	Security string `yaml:"security"`
	From     string `yaml:"from"`
	Username string `yaml:"username"`
	Password string `yaml:"password" json:"-"`
}

// EmailDeliveryConfig selects and configures the email provider.
type EmailDeliveryConfig struct {
	// Provider selects the email backend: "log" (default), "ses", "smtp".
	SMTP     SMTPConfig `yaml:"smtp"`
	Provider string     `yaml:"provider"`
	SES      SESConfig  `yaml:"ses"`
}

// SESConfig holds AWS SES credentials.
type SESConfig struct {
	Region    string `yaml:"region"`
	From      string `yaml:"from"`
	AccessKey string `yaml:"access_key"`
	SecretKey string `yaml:"secret_key"`
}

// TemplateConfig holds message template strings for verification
// codes. Templates use Go text/template syntax with {{.Code}}.
// Empty values use built-in defaults.
type TemplateConfig struct {
	SMS          string `yaml:"sms"`           // SMS body template
	EmailSubject string `yaml:"email_subject"` // email subject template
	EmailBody    string `yaml:"email_body"`    // email HTML body template
}
