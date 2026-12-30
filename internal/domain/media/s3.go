package media

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	kxerr "github.com/kerynex/kerynex-proto/errors"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/model"
	"github.com/minio/minio-go/v7"
)

// Clients supply Content-Length from the body. Browsers forbid setting it explicitly.
func (s *Service) signS3(ctx context.Context, id string, m *apiv1.PrepareUploadRequest) (*apiv1.PrepareUploadResponse, error) {
	h := http.Header{}
	h.Set("Content-Type", m.ContentType)
	h.Set("Content-Length", strconv.FormatInt(m.Size, 10))
	h.Set("If-None-Match", "*")
	expires := time.Now().Add(putTTL)
	u, err := s.presigner.PresignHeader(ctx, http.MethodPut, s.bucket, staging+id, putTTL, nil, h)
	if err != nil {
		return nil, errors.New("cannot sign S3 upload")
	}
	if u.Query().Get("X-Amz-SignedHeaders") != "content-length;content-type;host;if-none-match" {
		return nil, errors.New("missing signed S3 upload constraints")
	}
	return &apiv1.PrepareUploadResponse{
		SessionId: id, UploadUrl: u.String(), ExpiresAt: expires.UnixMilli(),
		Headers: map[string]string{"Content-Type": m.ContentType, "If-None-Match": "*"},
	}, nil
}

func (s *Service) completeS3(ctx context.Context, a *uploadSession) (*model.File, error) {
	purpose := sharedv1.MediaPurpose(a.Purpose)
	prefix, err := validateUpload(purpose, a.ContentType, a.Size)
	if err != nil {
		return nil, err
	}
	src, dst := staging+a.SessionID, prefix+a.SessionID
	head, err := s.minio.StatObject(ctx, s.bucket, src, minio.StatObjectOptions{})
	if err != nil || head.Size != a.Size || head.ContentType != a.ContentType || head.ETag == "" {
		return nil, kxerr.ErrFileIncomplete
	}
	f := &model.File{FileID: a.SessionID, UploaderID: a.UploaderID, Purpose: purpose, FileName: a.FileName, ContentType: a.ContentType, Size: a.Size, Checksum: head.ETag, CreatedAt: time.Now().UnixMilli()}
	if prefix == publicPrefix {
		opts := minio.GetObjectOptions{}
		if opts.SetRange(0, 511) != nil || opts.SetMatchETag(head.ETag) != nil {
			return nil, kxerr.ErrFileIncomplete
		}
		body, _, _, err := s.minio.GetObject(ctx, s.bucket, src, opts)
		if err != nil {
			return nil, kxerr.ErrFileIncomplete
		}
		data, err := io.ReadAll(io.LimitReader(body, 512))
		_ = body.Close()
		if err != nil || http.DetectContentType(data) != a.ContentType {
			return nil, kxerr.ErrUnsupportedFileType
		}
		f.PublicURL = s.publicObjectURL(dst)
	}
	// Copy inside the bucket. A changed source must never pass the earlier checks.
	_, err = s.minio.Client.CopyObject(ctx, minio.CopyDestOptions{Bucket: s.bucket, Object: dst, ReplaceMetadata: true, ContentType: a.ContentType},
		minio.CopySrcOptions{Bucket: s.bucket, Object: src, MatchETag: strconv.Quote(head.ETag)})
	if err != nil {
		return nil, errors.New("S3 promotion failed")
	}
	if err = s.files.Create(ctx, f); err != nil {
		return nil, err
	}
	_ = s.sessions.Delete(ctx, a)
	return f, nil
}
