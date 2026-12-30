package config

import (
	"fmt"
	"time"

	"github.com/kerynex/kerynex-x/kxconfig"
)

// WorkerConfig is the top-level configuration for the Worker process.
// Worker handles async tasks: webhook delivery, consuming from NATS
// JetStream.
type WorkerConfig struct {
	Health   kxconfig.ListenConfig `yaml:"health" json:"health"` // health check HTTP listener
	Postgres PostgresConfig        `yaml:"postgres" json:"postgres"`
	NATS     NATSConfig            `yaml:"nats" json:"nats"`
	FCM      FCMConfig             `yaml:"fcm" json:"fcm"`
	Log      kxconfig.LogConfig    `yaml:"log" json:"log"`
}

// FCMConfig controls Firebase Cloud Messaging delivery. CredentialsJSON is
// intended for secret-manager-backed deployments, while CredentialsPath is
// convenient for local development. Both are optional when Application
// Default Credentials are available.
type FCMConfig struct {
	Enabled          bool          `yaml:"enabled" json:"enabled"`
	ProjectID        string        `yaml:"project_id" json:"project_id"`
	CredentialsJSON  string        `yaml:"credentials_json" json:"credentials_json"`
	CredentialsPath  string        `yaml:"credentials_path" json:"credentials_path"`
	PackageName      string        `yaml:"package_name" json:"package_name"`
	SendTimeout      time.Duration `yaml:"send_timeout" json:"send_timeout"`
	PreviewMaxLength int           `yaml:"preview_max_length" json:"preview_max_length"`
}

func (c *FCMConfig) setDefaults() {
	if c.SendTimeout <= 0 {
		c.SendTimeout = 15 * time.Second
	}
	if c.PackageName == "" {
		c.PackageName = "io.github.kerynex.android"
	}
	if c.PreviewMaxLength <= 0 {
		c.PreviewMaxLength = 100
	}
}

// SetDefaults fills optional Worker settings.
func (c *WorkerConfig) SetDefaults() {
	c.FCM.setDefaults()
}

// Validate checks that all required Worker fields are set.
func (c *WorkerConfig) Validate() error {
	if c.NATS.URL == "" {
		return fmt.Errorf("nats.url is required")
	}
	if c.FCM.Enabled {
		if c.FCM.ProjectID == "" {
			return fmt.Errorf("fcm.project_id is required when FCM is enabled")
		}
		if c.FCM.CredentialsJSON != "" && c.FCM.CredentialsPath != "" {
			return fmt.Errorf("fcm.credentials_json and fcm.credentials_path are mutually exclusive")
		}
		if c.Postgres.Host == "" {
			return fmt.Errorf("postgres.host is required when FCM is enabled")
		}
	}
	return nil
}
