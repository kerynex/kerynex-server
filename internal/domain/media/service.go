package media

import (
	"context"
	"time"

	kxerr "github.com/kerynex/kerynex-proto/errors"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-server/internal/model"
	"github.com/kerynex/kerynex-x/kxlog"
	"github.com/minio/minio-go/v7"
	"go.uber.org/zap"
)

const (
	downloadURLTTL = 5 * time.Minute
	publicPrefix   = "public/"
	privatePrefix  = "private/"
	maxAvatarSize  = 5 * 1024 * 1024 // 5 MB
)

// allowedMIME maps media purpose to allowed content types.
var allowedMIME = map[sharedv1.MediaPurpose]map[string]bool{
	sharedv1.MediaPurpose_MEDIA_PURPOSE_AVATAR: {
		"image/jpeg": true, "image/png": true, "image/webp": true,
	},
	sharedv1.MediaPurpose_MEDIA_PURPOSE_GROUP_AVATAR: {
		"image/jpeg": true, "image/png": true, "image/webp": true,
	},
	sharedv1.MediaPurpose_MEDIA_PURPOSE_MESSAGE: nil, // all types allowed
}

// Service implements media business logic.
type Service struct {
	limits         config.MediaLimits
	promotions     chan struct{}
	oss            *ossStore
	presigner      *minio.Core
	CanDownload    func(context.Context, int32, string) (bool, error)
	files          Repository
	sessions       *SessionStore
	minio          *minio.Core
	bucket         string
	publicURLs     PublicURLBuilder
	downloadSigner DownloadURLSigner
}

func NewServiceWithURLs(files Repository, sessions *SessionStore, mc, presigner *minio.Core, bucket string, publicURLs PublicURLBuilder, downloadSigner DownloadURLSigner) *Service {
	return &Service{files: files, sessions: sessions, minio: mc, presigner: presigner, bucket: bucket, publicURLs: publicURLs, downloadSigner: downloadSigner}
}

func (s *Service) GetDownloadURL(ctx context.Context, uid int32, fileID string) (string, int64, error) {
	if err := s.budget(ctx, uid, "sign", 0); err != nil {
		return "", 0, err
	}
	f, err := s.files.FindByID(ctx, fileID)
	if err != nil {
		return "", 0, err
	}
	if f == nil || f.Purpose != sharedv1.MediaPurpose_MEDIA_PURPOSE_MESSAGE {
		return "", 0, kxerr.ErrFileNotFound
	}

	if f.UploaderID != uid {
		if s.CanDownload == nil {
			return "", 0, kxerr.ErrFileNotFound
		}
		ok, err := s.CanDownload(ctx, uid, fileID)
		if err != nil {
			return "", 0, err
		}
		if !ok {
			return "", 0, kxerr.ErrFileNotFound
		}
	}
	objectKey := privatePrefix + fileID
	downloadURL, expiresAt, err := s.downloadSigner.SignDownloadURL(ctx, s.bucket, objectKey, downloadURLTTL)
	if err != nil {
		return "", 0, err
	}

	kxlog.Debug("media: presigned download URL",
		zap.String("file_id", fileID),
	)

	return downloadURL, expiresAt, nil
}

func (s *Service) CompleteUpload(ctx context.Context, uploaderID int32, sessionID string) (*model.File, error) {
	if err := s.budget(ctx, uploaderID, "part", 0); err != nil {
		return nil, err
	}
	unlock, err := s.sessions.lock(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	defer unlock()
	sess, err := s.sessions.Find(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if sess == nil {
		return nil, kxerr.ErrUploadSessionNotFound
	}
	if sess.UploaderID != uploaderID {
		return nil, kxerr.ErrUploadSessionNotFound
	}

	if sess.Store != s.storeID() || time.Since(time.UnixMilli(sess.CreatedAt)) > sessionTTL {
		return nil, kxerr.ErrUploadSessionExpired
	}
	if sess.Size >= largeFileBytes && s.promotions != nil {
		select {
		case s.promotions <- struct{}{}:
			defer func() { <-s.promotions }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if time.Since(time.UnixMilli(sess.CreatedAt)) > sessionTTL {
			return nil, kxerr.ErrUploadSessionExpired
		}
	}
	if s.oss != nil {
		return s.completeOSS(ctx, sess)
	}
	return s.completeS3(ctx, sess)
}

func (s *Service) publicObjectURL(objectKey string) string {
	return s.publicURLs.PublicURL(objectKey)
}
