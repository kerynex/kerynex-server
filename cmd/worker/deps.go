package main

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"

	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-server/internal/infra"
	"github.com/kerynex/kerynex-x/kxlog"
)

// deps holds all infrastructure clients the Worker process needs.
type deps struct {
	PG *pgxpool.Pool
	NC *nats.Conn
	JS nats.JetStreamContext
}

func setup(ctx context.Context, cfg *config.WorkerConfig) (*deps, error) {
	kxlog.Setup(cfg.Log.Level)

	nc, js, err := infra.NewNATS(cfg.NATS)
	if err != nil {
		return nil, err
	}

	if err := infra.EnsureStreams(js, cfg.NATS.DenyStreamRecreate); err != nil {
		nc.Close()
		return nil, err
	}

	var pg *pgxpool.Pool
	if cfg.FCM.Enabled {
		pg, err = infra.NewPostgres(ctx, cfg.Postgres)
		if err != nil {
			nc.Close()
			return nil, err
		}
	}

	return &deps{
		PG: pg,
		NC: nc,
		JS: js,
	}, nil
}

func (d *deps) Close() {
	d.NC.Close()
	if d.PG != nil {
		d.PG.Close()
	}
	kxlog.Sync()
}
