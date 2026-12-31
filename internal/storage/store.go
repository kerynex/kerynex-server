// Package storage routes messages and per-user update logs independently.
package storage

import (
	"context"
	"fmt"

	"github.com/gocql/gocql"
	"github.com/jackc/pgx/v5/pgxpool"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-server/internal/infra"
)

// Window represents (After, Through] in message ID order. Limit includes
// the extra visible row used for pagination.
type Window struct {
	After, Through int64
	ThreadRootID   int64 // Zero selects the full conversation.
	Forward        bool
	Limit          int
}

type Messages interface {
	UpsertMessage(context.Context, *sharedv1.MessageEnvelope) error
	GetMessage(ctx context.Context, conversationID, messageID int64) (*sharedv1.MessageEnvelope, error)
	History(ctx context.Context, userID int32, conversationID int64, w Window) ([]*sharedv1.MessageEnvelope, error)
	VisibleByIDs(ctx context.Context, userID int32, conversationID int64, ids []int64) (map[int64]*sharedv1.MessageEnvelope, error)
	DeleteUserMessages(ctx context.Context, userID int32, conversationID int64, ids []int64) (int32, error)
}

type Updates interface {
	GetCurrentSN(context.Context, int32) (int32, error)
	InsertUpdate(ctx context.Context, userID, sn int32, body []byte) (bool, error)
	GetDifference(ctx context.Context, userID, afterSN int32, maxBatch int) ([]*sharedv1.SnUpdate, error)
}

type Stores struct {
	Messages Messages
	Updates  Updates
	sc       *gocql.Session
}

type postgres struct{ pool *pgxpool.Pool }
type scylla struct{ session *gocql.Session }

// Open shares the application's PostgreSQL pool and owns at most one CQL session.
func Open(ctx context.Context, pool *pgxpool.Pool, cfg config.StorageConfig, sc config.ScyllaConfig) (*Stores, error) {
	if err := cfg.Validate(sc); err != nil {
		return nil, err
	}
	pg := postgres{pool}
	s := &Stores{Messages: pg, Updates: pg}
	if cfg.NeedsScylla() {
		session, err := infra.NewScylla(sc)
		if err != nil {
			return nil, err
		}
		s.sc = session
		if cfg.Message == config.Scylla {
			s.Messages = scylla{session}
		}
		if cfg.Update == config.Scylla {
			s.Updates = scylla{session}
		}
	}
	if err := bind(ctx, pool, cfg); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// The singleton key serializes concurrent first starts. Never silently switch
// to an empty backend when a process is restarted with a different config.
func bind(ctx context.Context, pool *pgxpool.Pool, cfg config.StorageConfig) error {
	_, err := pool.Exec(ctx, `INSERT INTO storage_backends(message_backend,update_backend) VALUES ($1,$2)
 ON CONFLICT (singleton) DO NOTHING`, cfg.Message, cfg.Update)
	if err != nil {
		return fmt.Errorf("register storage backends (apply PostgreSQL migrations first): %w", err)
	}
	var stored config.StorageConfig
	err = pool.QueryRow(ctx, `SELECT message_backend,update_backend FROM storage_backends WHERE singleton`).Scan(&stored.Message, &stored.Update)
	if err != nil {
		return fmt.Errorf("read storage backends: %w", err)
	}
	if stored != cfg {
		return fmt.Errorf("storage mismatch: database uses message=%s update=%s, configured message=%s update=%s; migrate data before changing backends", stored.Message, stored.Update, cfg.Message, cfg.Update)
	}
	return nil
}

func (s *Stores) Close() {
	if s.sc != nil {
		s.sc.Close()
	}
}
