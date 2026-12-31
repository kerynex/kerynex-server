package media

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-server/internal/model"
)

// Repository defines database operations for the files table.
type Repository interface {
	track(context.Context, string, string, string, int32, int64, config.MediaLimits) error
	cleanupOne(context.Context, string, removeObjects) (bool, error)
	Create(ctx context.Context, f *model.File) error
	FindByID(ctx context.Context, fileID string) (*model.File, error)
}

const fileColumns = `file_id, uploader_id, purpose, content_type, file_name,
	size, checksum, width, height, duration_ms, thumbnail_file_id,
	public_url, created_at`

// PGRepo implements Repository using PostgreSQL.
type PGRepo struct {
	pool *pgxpool.Pool
}

var _ Repository = (*PGRepo)(nil)

func NewPGRepo(pool *pgxpool.Pool) *PGRepo {
	return &PGRepo{pool: pool}
}

func (r *PGRepo) Create(ctx context.Context, f *model.File) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var active bool
	if err := tx.QueryRow(ctx, "SELECT NOT retired FROM users WHERE id=$1 FOR SHARE", f.UploaderID).Scan(&active); err != nil {
		return err
	}
	if !active {
		return errors.New("uploader no longer active")
	}
	// Exchange half the reservation for the permanent charge atomically.
	tag, err := tx.Exec(ctx, "UPDATE media_cleanup SET reserved_bytes=greatest($2::bigint,16384) WHERE file_id=$1 AND reserved_bytes>=2*greatest($2::bigint,16384)", f.FileID, f.Size)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("missing media reservation")
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO files (file_id, uploader_id, purpose, content_type, file_name,
			size, checksum, width, height, duration_ms, thumbnail_file_id,
			public_url, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
		f.FileID, f.UploaderID, f.Purpose, f.ContentType, f.FileName,
		f.Size, f.Checksum, f.Width, f.Height, f.DurationMS, f.ThumbnailFileID,
		f.PublicURL, f.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("create file: %w", err)
	}
	return tx.Commit(ctx)
}

func (r *PGRepo) FindByID(ctx context.Context, fileID string) (*model.File, error) {
	var f model.File
	err := r.pool.QueryRow(ctx, `SELECT `+fileColumns+` FROM files WHERE file_id = $1 AND NOT EXISTS (SELECT 1 FROM users WHERE id=uploader_id AND retired)`, fileID).Scan(
		&f.FileID, &f.UploaderID, &f.Purpose, &f.ContentType, &f.FileName,
		&f.Size, &f.Checksum, &f.Width, &f.Height, &f.DurationMS, &f.ThumbnailFileID,
		&f.PublicURL, &f.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find file: %w", err)
	}
	return &f, nil
}
