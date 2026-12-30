package model

import sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"

// File represents a row in the files table.
type File struct {
	FileID          string                `db:"file_id"` // UUID v7
	UploaderID      int32                 `db:"uploader_id"`
	Purpose         sharedv1.MediaPurpose `db:"purpose"`
	ContentType     string                `db:"content_type"`
	FileName        string                `db:"file_name"`
	Size            int64                 `db:"size"`              // bytes
	Checksum        string                `db:"checksum"`          // SHA-256
	Width           int32                 `db:"width"`             // 0 = not applicable
	Height          int32                 `db:"height"`            // 0 = not applicable
	DurationMS      int64                 `db:"duration_ms"`       // 0 = not applicable
	ThumbnailFileID string                `db:"thumbnail_file_id"` // empty = no thumbnail
	PublicURL       string                `db:"public_url"`        // AVATAR/GROUP_AVATAR only
	CreatedAt       int64                 `db:"created_at"`        // Unix ms
}

// ToMediaFileInfo converts a File to the shared proto MediaFileInfo.
func (f *File) ToMediaFileInfo() *sharedv1.MediaFileInfo {
	return &sharedv1.MediaFileInfo{
		FileId:          f.FileID,
		FileName:        f.FileName,
		ContentType:     f.ContentType,
		Size:            f.Size,
		Checksum:        f.Checksum,
		Width:           f.Width,
		Height:          f.Height,
		DurationMs:      f.DurationMS,
		ThumbnailFileId: f.ThumbnailFileID,
		PublicUrl:       f.PublicURL,
	}
}
