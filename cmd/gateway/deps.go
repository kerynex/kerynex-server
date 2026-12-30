package main

import (
	"context"
	"github.com/kerynex/kerynex-x/kxlog"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"
	"github.com/redis/go-redis/v9"

	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-server/internal/infra"
)

// deps holds all infrastructure clients the Gateway process needs.
type deps struct {
	Redis redis.UniversalClient
	DB    *pgxpool.Pool
	NC    *nats.Conn
	JS    nats.JetStreamContext
}

func setup(ctx context.Context, cfg *config.GatewayConfig) (*deps, error) {
	kxlog.Setup(cfg.Log.Level)

	rdb, err := infra.NewRedis(ctx, cfg.Redis)
	if err != nil {
		return nil, err
	}

	db, err := infra.NewPostgres(ctx, cfg.Postgres)
	if err != nil {
		_ = rdb.Close()
		return nil, err
	}

	nc, js, err := infra.NewNATS(cfg.NATS)
	if err != nil {
		db.Close()
		_ = rdb.Close()
		return nil, err
	}

	return &deps{
		Redis: rdb,
		DB:    db,
		NC:    nc,
		JS:    js,
	}, nil
}

func (d *deps) Close() {
	d.NC.Close()
	d.DB.Close()
	_ = d.Redis.Close()
	kxlog.Sync()
}
