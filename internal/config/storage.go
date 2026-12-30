package config

import "fmt"

const (
	Postgres = "postgres"
	Scylla   = "scylla"
)

// StorageConfig selects the primary store for each independently routed data set.
type StorageConfig struct {
	Message string `yaml:"message" json:"message"`
	Update  string `yaml:"update" json:"update"`
}

func (c *StorageConfig) setDefaults() {
	if c.Message == "" {
		c.Message = Scylla
	}
	if c.Update == "" {
		c.Update = Scylla
	}
}

func (c StorageConfig) NeedsScylla() bool {
	return c.Message == Scylla || c.Update == Scylla
}

func (c StorageConfig) Validate(sc ScyllaConfig) error {
	if c.Message != Postgres && c.Message != Scylla {
		return fmt.Errorf("storage.message must be postgres or scylla")
	}
	if c.Update != Postgres && c.Update != Scylla {
		return fmt.Errorf("storage.update must be postgres or scylla")
	}
	if c.NeedsScylla() {
		if len(sc.Hosts) == 0 {
			return fmt.Errorf("scylla.hosts is required")
		}
		if sc.Keyspace == "" {
			return fmt.Errorf("scylla.keyspace is required")
		}
	}
	return nil
}
