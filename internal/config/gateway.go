package config

import (
	"fmt"
	"time"

	"github.com/kerynex/kerynex-x/kxconfig"
)

// GatewayConfig is the top-level configuration for the Gateway process.
// Gateway manages WebSocket long connections: authentication, heartbeat,
// and server-side push delivery via NATS subscription.
type GatewayConfig struct {
	Listen   kxconfig.ListenConfig `yaml:"listen"`
	Redis    RedisConfig           `yaml:"redis"`
	NATS     NATSConfig            `yaml:"nats"`
	Postgres PostgresConfig        `yaml:"postgres"`
	CORS     kxconfig.CORSConfig   `yaml:"cors"`
	Log      kxconfig.LogConfig    `yaml:"log"`

	// HeartbeatInterval is the expected client ping interval.
	HeartbeatInterval time.Duration `yaml:"heartbeat_interval"`
	// AuthTimeout is the max time a client has to authenticate after
	// connecting.
	AuthTimeout time.Duration `yaml:"auth_timeout"`
}

// SetDefaults fills zero-valued fields with sensible defaults.
func (c *GatewayConfig) SetDefaults() {
	if c.HeartbeatInterval == 0 {
		c.HeartbeatInterval = 30 * time.Second
	}
	if c.AuthTimeout == 0 {
		c.AuthTimeout = 30 * time.Second
	}
	if c.Postgres.MaxConns == 0 {
		c.Postgres.MaxConns = 5
	}
}

// Validate checks that all required Gateway fields are set.
func (c *GatewayConfig) Validate() error {
	if c.Postgres.Host == "" {
		return fmt.Errorf("postgres.host is required")
	}
	if len(c.Redis.Addrs) == 0 {
		return fmt.Errorf("redis.addrs is required")
	}
	if c.NATS.URL == "" {
		return fmt.Errorf("nats.url is required")
	}
	return nil
}
