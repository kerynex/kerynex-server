package media

import (
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/stretchr/testify/require"
)

func TestS3SignedConstraints(t *testing.T) {
	for _, tc := range []struct {
		name, endpoint, host, path string
		style                      minio.BucketLookupType
	}{
		{"virtual-host", "s3.us-west-2.amazonaws.com", "test-media.s3.dualstack.us-west-2.amazonaws.com", "/staging/object", minio.BucketLookupAuto},
		{"path", "storage.example.org", "storage.example.org", "/test-media/staging/object", minio.BucketLookupPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := minio.New(tc.endpoint, &minio.Options{
				Secure: true, Region: "us-west-2", BucketLookup: tc.style,
				Creds: credentials.NewStaticV4(uuid.NewString(), uuid.NewString(), ""),
			})
			require.NoError(t, err)
			svc := Service{bucket: "test-media", presigner: &minio.Core{Client: c}}
			target, err := svc.signS3(t.Context(), "object", &apiv1.PrepareUploadRequest{ContentType: "image/png", Size: 128})
			require.NoError(t, err)
			u, err := url.Parse(target.UploadUrl)
			require.NoError(t, err)
			require.Equal(t, "https", u.Scheme)
			require.Equal(t, tc.host, u.Host)
			require.Equal(t, tc.path, u.Path)
			require.Equal(t, "content-length;content-type;host;if-none-match", u.Query().Get("X-Amz-SignedHeaders"))
			require.Equal(t, "300", u.Query().Get("X-Amz-Expires"))
			require.Equal(t, map[string]string{"Content-Type": "image/png", "If-None-Match": "*"}, target.Headers)
			require.WithinDuration(t, time.Now().Add(putTTL), time.UnixMilli(target.ExpiresAt), time.Second)
		})
	}
}
