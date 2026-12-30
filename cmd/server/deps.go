package main

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-server/internal/infra"
	"github.com/kerynex/kerynex-server/internal/storage"
	"github.com/kerynex/kerynex-x/kxlog"
	"github.com/minio/minio-go/v7"
	"github.com/nats-io/nats.go"
	"github.com/redis/go-redis/v9"
)

// deps holds all infrastructure clients the Server process needs.
type deps struct {
	stopBackground func()
	PG             *pgxpool.Pool
	Stores         *storage.Stores
	Redis          redis.UniversalClient
	NC             *nats.Conn
	JS             nats.JetStreamContext
	MinIO          *minio.Core
	Pub            *infra.Publisher
	BG             *infra.BackgroundGroup
}

func setup(ctx context.Context, cfg *config.ServerConfig) (*deps, error) {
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

	var mc *minio.Core
	if cfg.Media.IsEnabled() && cfg.Media.Provider != "oss" {
		mc, err = infra.NewMinIO(cfg.MinIO)
		if err != nil {
			nc.Close()
			_ = rdb.Close()
			stores.Close()
			pg.Close()
			return nil, err
		}

	}
	if err := infra.EnsureStreams(js, cfg.NATS.DenyStreamRecreate); err != nil {
		nc.Close()
		_ = rdb.Close()
		stores.Close()
		pg.Close()
		return nil, err
	}

	if mc != nil && cfg.MinIO.EnsureBucketEnabled() {
		err := infra.EnsureBucket(ctx, mc, cfg.MinIO.Bucket)
		if err == nil && cfg.MinIO.ManagedAvatars {
			err = infra.EnsureSingleHostAvatars(ctx, mc, cfg.MinIO.Bucket)
		}
		if err != nil {
			nc.Close()
			_ = rdb.Close()
			stores.Close()
			pg.Close()
			return nil, err
		}
	}

	pub := infra.NewPublisher(js)
	bg := infra.NewBackgroundGroup(64, 10*time.Second)

	return &deps{
		PG:     pg,
		Stores: stores,
		Redis:  rdb,
		NC:     nc,
		JS:     js,
		MinIO:  mc,
		Pub:    pub,
		BG:     bg,
	}, nil
}

// Close shuts down all infrastructure clients.
func (d *deps) Close() {
	if d.stopBackground != nil {
		d.stopBackground()
	}
	d.BG.Shutdown()
	d.NC.Close()
	_ = d.Redis.Close()
	d.Stores.Close()
	d.PG.Close()
	kxlog.Sync()
}
