// Package postgres provides embedded, transactional application migrations.
package postgres

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"strconv"
	"strings"
)

//go:embed migrations/*.up.sql
var migrations embed.FS

// Migrate applies pending migrations under one database advisory lock.
func Migrate(ctx context.Context, pool *pgxpool.Pool) (int64, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, "SET LOCAL lock_timeout='10s'; SELECT pg_advisory_xact_lock(729181002)"); err != nil {
		return 0, err
	}
	if _, err = tx.Exec(ctx, "CREATE TABLE IF NOT EXISTS public.schema_migrations(version bigint NOT NULL PRIMARY KEY, dirty boolean NOT NULL)"); err != nil {
		return 0, err
	}
	var version int64
	var dirty bool
	err = tx.QueryRow(ctx, "SELECT version,dirty FROM public.schema_migrations LIMIT 1").Scan(&version, &dirty)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	if dirty {
		return 0, fmt.Errorf("database migration is dirty; inspect before deploying")
	}
	if version == 0 {
		var exists bool
		if err = tx.QueryRow(ctx, "SELECT to_regclass('public.users') IS NOT NULL").Scan(&exists); err != nil {
			return 0, err
		}
		if exists {
			return 0, fmt.Errorf("refusing to initialize an untracked database")
		}
	} else {
		var ready bool
		if err = tx.QueryRow(ctx, `SELECT to_regclass('public.message_sequences') IS NOT NULL
            AND to_regclass('public.verification_budgets') IS NOT NULL
            AND EXISTS (SELECT 1 FROM information_schema.columns
                        WHERE table_schema='public' AND table_name='device_sessions' AND column_name='session_id')`).Scan(&ready); err != nil {
			return 0, err
		}
		if !ready {
			return 0, fmt.Errorf("incomplete database schema")
		}
	}
	entries, err := migrations.ReadDir("migrations")
	if err != nil {
		return 0, err
	}
	var latest int64
	for _, entry := range entries {
		next, parseErr := strconv.ParseInt(strings.SplitN(entry.Name(), "_", 2)[0], 10, 64)
		if parseErr != nil {
			return 0, parseErr
		}
		latest = next
		if next <= version {
			continue
		}
		sql, readErr := migrations.ReadFile("migrations/" + entry.Name())
		if readErr != nil {
			return 0, readErr
		}
		if _, err = tx.Exec(ctx, string(sql)); err != nil {
			return 0, fmt.Errorf("migration %d: %w", next, err)
		}
		version = next
	}
	if version > latest {
		return 0, fmt.Errorf("database schema %d is newer than binary %d", version, latest)
	}
	if _, err = tx.Exec(ctx, "DELETE FROM public.schema_migrations"); err != nil {
		return 0, err
	}
	if _, err = tx.Exec(ctx, "INSERT INTO public.schema_migrations(version,dirty) VALUES($1,false)", version); err != nil {
		return 0, err
	}
	return version, tx.Commit(ctx)
}
