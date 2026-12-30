package config

import (
	"os"
	"testing"

	"github.com/kerynex/kerynex-x/kxconfig"
	"github.com/stretchr/testify/require"
)

func TestStorageSelection(t *testing.T) {
	for _, name := range []string{"server", "sync"} {
		t.Run(name, func(t *testing.T) {
			var data []byte
			var err error
			if name == "server" {
				data, err = os.ReadFile("../../configs/server.docker.yaml")
			} else {
				data, err = os.ReadFile("../../configs/sync.docker.yaml")
			}
			require.NoError(t, err)
			var cfg kxconfig.Config
			var storage *StorageConfig
			var sc *ScyllaConfig
			if name == "server" {
				c := &ServerConfig{}
				cfg, storage, sc = c, &c.Storage, &c.Scylla
			} else {
				c := &SyncConfig{}
				cfg, storage, sc = c, &c.Storage, &c.Scylla
			}
			require.NoError(t, kxconfig.Load(t.Context(), cfg, kxconfig.NewStaticSource(data, kxconfig.FormatYAML)))
			*storage = StorageConfig{}
			cfg.SetDefaults()
			require.Equal(t, StorageConfig{Message: Scylla, Update: Scylla}, *storage)
			for _, m := range []string{Postgres, Scylla} {
				for _, u := range []string{Postgres, Scylla} {
					*storage = StorageConfig{Message: m, Update: u}
					require.NoError(t, cfg.Validate())
					require.Equal(t, m == Scylla || u == Scylla, storage.NeedsScylla())
				}
			}
			*sc = ScyllaConfig{}
			*storage = StorageConfig{Message: Postgres, Update: Postgres}
			require.NoError(t, cfg.Validate())
			storage.Message = Scylla
			require.ErrorContains(t, cfg.Validate(), "scylla.hosts")
			storage.Message = Postgres
			storage.Update = Scylla
			require.ErrorContains(t, cfg.Validate(), "scylla.hosts")
			storage.Update = "unknown"
			require.ErrorContains(t, cfg.Validate(), "storage.update")
			storage.Message = "unknown"
			require.ErrorContains(t, cfg.Validate(), "storage.message")
		})
	}
}
