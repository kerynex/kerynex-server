package media

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"
	kxerr "github.com/kerynex/kerynex-proto/errors"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-server/internal/model"
)

const staging = "staging/"
const putTTL = 5 * time.Minute

type ossStore struct{ public, internal *oss.Client }

func NewOSSService(files *PGRepo, sessions *SessionStore, c config.MediaConfig) *Service {
	o := c.OSS
	client := func(endpoint string) *oss.Client {
		cfg := oss.LoadDefaultConfig().WithRegion(o.Region).WithCredentialsProvider(credentials.NewStaticCredentialsProvider(o.AccessKey, o.SecretKey)).
			WithAdditionalHeaders([]string{"content-length"}).WithConnectTimeout(5 * time.Second).WithReadWriteTimeout(20 * time.Second)
		if endpoint != "" {
			cfg.WithEndpoint(endpoint)
		}
		return oss.NewClient(cfg)
	}
	if o.InternalEndpoint == "" {
		o.InternalEndpoint = o.Endpoint
	}
	store := &ossStore{client(o.Endpoint), client(o.InternalEndpoint)}
	s := NewServiceWithURLs(files, sessions, nil, nil, o.Bucket, NewBaseURLPublicURLBuilder(c.PublicBaseURL), store)
	s.oss = store
	return s
}

func (o *ossStore) SignDownloadURL(ctx context.Context, bucket, key string, ttl time.Duration) (string, int64, error) {
	result, err := o.public.Presign(ctx, &oss.GetObjectRequest{Bucket: &bucket, Key: &key, ResponseContentDisposition: oss.Ptr("attachment")}, oss.PresignExpires(ttl))
	if err != nil {
		return "", 0, errors.New("cannot sign OSS download")
	}
	return result.URL, result.Expiration.UnixMilli(), nil
}

func (s *Service) signOSS(ctx context.Context, id string, m *apiv1.PrepareUploadRequest) (*apiv1.PrepareUploadResponse, error) {
	put, err := s.oss.public.Presign(ctx, &oss.PutObjectRequest{Bucket: &s.bucket, Key: oss.Ptr(staging + id), ContentType: &m.ContentType, ContentLength: &m.Size, ForbidOverwrite: oss.Ptr("true")}, oss.PresignExpires(putTTL))
	if err != nil {
		return nil, errors.New("cannot sign OSS upload")
	}
	h := http.Header{}
	for k, v := range put.SignedHeaders {
		h.Set(k, v)
	}
	if h.Get("Content-Length") != strconv.FormatInt(m.Size, 10) || h.Get("Content-Type") != m.ContentType || h.Get("X-Oss-Forbid-Overwrite") != "true" {
		return nil, errors.New("missing signed upload constraints")
	}
	return &apiv1.PrepareUploadResponse{SessionId: id, UploadUrl: put.URL, ExpiresAt: put.Expiration.UnixMilli(), Headers: map[string]string{"Content-Type": m.ContentType, "x-oss-forbid-overwrite": "true"}}, nil
}

// Promote only the checked version. A replay of the PUT can never modify the final object.
func (s *Service) completeOSS(ctx context.Context, a *uploadSession) (*model.File, error) {
	if a.Purpose == 0 {
		return nil, kxerr.ErrUploadSessionExpired
	}
	purpose := sharedv1.MediaPurpose(a.Purpose)
	prefix, err := validateUpload(purpose, a.ContentType, a.Size)
	if err != nil {
		return nil, err
	}
	src, dst := staging+a.SessionID, prefix+a.SessionID
	c := s.oss.internal
	head, err := c.HeadObject(ctx, &oss.HeadObjectRequest{Bucket: &s.bucket, Key: &src})
	if err != nil || head.ContentLength != a.Size || oss.ToString(head.ContentType) != a.ContentType || oss.ToString(head.ETag) == "" {
		return nil, kxerr.ErrFileIncomplete
	}
	f := &model.File{FileID: a.SessionID, UploaderID: a.UploaderID, Purpose: purpose, FileName: a.FileName, ContentType: a.ContentType, Checksum: strings.Trim(*head.ETag, "\""), Size: a.Size, CreatedAt: time.Now().UnixMilli()}
	if prefix == publicPrefix {
		obj, err := c.GetObject(ctx, &oss.GetObjectRequest{Bucket: &s.bucket, Key: &src, Range: oss.Ptr("bytes=0-511"), IfMatch: head.ETag})
		if err != nil {
			return nil, kxerr.ErrFileIncomplete
		}
		data, err := io.ReadAll(io.LimitReader(obj.Body, 512))
		_ = obj.Body.Close()
		if err != nil || http.DetectContentType(data) != a.ContentType {
			return nil, kxerr.ErrUnsupportedFileType
		}
		f.PublicURL = s.publicObjectURL(dst)
	}
	_, err = c.CopyObject(ctx, &oss.CopyObjectRequest{Bucket: &s.bucket, Key: &dst, SourceBucket: &s.bucket, SourceKey: &src, IfMatch: head.ETag, MetadataDirective: oss.Ptr("REPLACE"), ContentType: &a.ContentType})
	if err != nil {
		return nil, errors.New("OSS object promotion failed")
	}
	if err = s.files.Create(ctx, f); err != nil {
		return nil, err
	}
	_ = s.sessions.Delete(ctx, a)
	return f, nil
}
