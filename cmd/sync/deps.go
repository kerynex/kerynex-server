package main

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-server/internal/infra"
	"github.com/kerynex/kerynex-server/internal/storage"
	"github.com/kerynex/kerynex-x/kxlog"
	"github.com/nats-io/nats.go"
	"github.com/redis/go-redis/v9"
)

// deps holds all infrastructure clients the Sync process needs.
type deps struct {
	PG     *pgxpool.Pool
	Stores *storage.Stores
	Redis  redis.UniversalClient
	NC     *nats.Conn
	JS     nats.JetStreamContext
	Pub    *infra.Publisher
}

func setup(ctx context.Context, cfg *config.SyncConfig) (*deps, error) {
	kxlog.Setup(cfg.Log.Level)

	pg, err := infra.NewPostgres(ctx, cfg.Postgres)
	if err != nil {
		return nil, err
	}

	stores, err := storage.Open(ctx, pg, cfg.Storage, cfg.Scylla)
	if err != nil {
		pg.Close()
		return nil, err
	}

	rdb, err := infra.NewRedis(ctx, cfg.Redis)
	if err != nil {
		stores.Close()
		pg.Close()
		return nil, err
	}

	nc, js, err := infra.NewNATS(cfg.NATS)
	if err != nil {
		_ = rdb.Close()
		stores.Close()
		pg.Close()
		return nil, err
	}

	pub := infra.NewPublisher(js)

	if err := infra.EnsureStreams(js, cfg.NATS.DenyStreamRecreate); err != nil {
		nc.Close()
		_ = rdb.Close()
		stores.Close()
		pg.Close()
		return nil, err
	}

	return &deps{
		PG:     pg,
		Stores: stores,
		Redis:  rdb,
		NC:     nc,
		JS:     js,
		Pub:    pub,
	}, nil
}

func (d *deps) Close() {
	d.NC.Close()
	_ = d.Redis.Close()
	d.Stores.Close()
	d.PG.Close()
	kxlog.Sync()
}
