package config

import (
	"fmt"

	"github.com/kerynex/kerynex-x/kxconfig"
)

// SyncConfig is the top-level configuration for the Sync process.
// Sync consumes message events and SnUpdate events from NATS,
// persists messages and updates, and routes pushes.
type SyncConfig struct {
	Health   kxconfig.ListenConfig `yaml:"health"` // health check HTTP listener
	Postgres PostgresConfig        `yaml:"postgres"`
	Storage  StorageConfig         `yaml:"storage" json:"storage"`
	Scylla   ScyllaConfig          `yaml:"scylla"`
	Redis    RedisConfig           `yaml:"redis"`
	NATS     NATSConfig            `yaml:"nats"`
	Diff     DiffConfig            `yaml:"diff"`
	Log      kxconfig.LogConfig    `yaml:"log"`
}

// DiffConfig holds parameters for the GetDifference sync RPC.
type DiffConfig struct {
	MaxGap   int32 `yaml:"max_gap"`   // gap threshold triggering full resync (default 1000)
	MaxBatch int   `yaml:"max_batch"` // max updates per GetDifference response (default 100)
}

func (c *DiffConfig) setDefaults() {
	if c.MaxGap <= 0 {
		c.MaxGap = 1000
	}
	if c.MaxBatch <= 0 {
		c.MaxBatch = 100
	}
}

// SetDefaults fills zero-valued fields with sensible defaults.
func (c *SyncConfig) SetDefaults() {
	c.Storage.setDefaults()
	c.Scylla.setDefaults()
	c.Diff.setDefaults()
}

// Validate checks that all required Sync fields are set.
func (c *SyncConfig) Validate() error {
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
	return nil
}
