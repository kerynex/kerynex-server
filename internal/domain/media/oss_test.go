package media

import (
	"net/url"
	"testing"
	"time"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/google/uuid"
	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/stretchr/testify/require"
)

func TestOSSSignedConstraints(t *testing.T) {
	s := NewOSSService(nil, nil, config.MediaConfig{OSS: config.OSSConfig{Region: "cn-hangzhou", AccessKey: uuid.NewString(), SecretKey: uuid.NewString(), Bucket: "local-test", InternalEndpoint: "https://internal.invalid"}})
	r, err := s.oss.public.Presign(t.Context(), &oss.PutObjectRequest{Bucket: &s.bucket, Key: oss.Ptr("staging/abc"), ContentLength: oss.Ptr(int64(123)), ContentType: oss.Ptr("text/plain"), ForbidOverwrite: oss.Ptr("true")}, oss.PresignExpires(putTTL))
	require.NoError(t, err)
	u, err := url.Parse(r.URL)
	require.NoError(t, err)
	require.Equal(t, "local-test.oss-cn-hangzhou.aliyuncs.com", u.Hostname())
	require.Equal(t, "content-length", u.Query().Get("x-oss-additional-headers"))
	require.Equal(t, "123", r.SignedHeaders["Content-Length"])
	require.Equal(t, "true", r.SignedHeaders["X-Oss-Forbid-Overwrite"])
	require.Equal(t, "text/plain", r.SignedHeaders["Content-Type"])
	require.WithinDuration(t, time.Now().Add(putTTL), r.Expiration, 2*time.Second)
}
