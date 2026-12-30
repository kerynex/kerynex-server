package infra_test

import (
	"context"
	"net/url"
	"testing"
	"time"

	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/kerynex/kerynex-server/internal/domain/media"
	"github.com/kerynex/kerynex-server/internal/infra"
	"github.com/stretchr/testify/require"
)

func TestNewMinIOPresignerWithEndpointPathStyle(t *testing.T) {
	cfg := config.MinIOConfig{
		Endpoint:  "minio:9000",
		AccessKey: "fixture-access",
		SecretKey: "fixture-secret",
		Bucket:    "kerynex",
		UseSSL:    false,
	}

	core, err := infra.NewMinIOPresignerWithEndpoint(cfg, "localhost:9000", true)
	require.NoError(t, err)

	signer := media.NewS3DownloadURLSigner(core)
	signedURL, _, err := signer.SignDownloadURL(context.Background(), cfg.Bucket, "private/file-id", time.Hour)
	require.NoError(t, err)

	parsed, err := url.Parse(signedURL)
	require.NoError(t, err)
	require.Equal(t, "localhost:9000", parsed.Host)
	require.Equal(t, "/kerynex/private/file-id", parsed.Path)
	require.NotEmpty(t, parsed.Query().Get("X-Amz-Signature"))
}

func TestNewMinIOPresignerWithEndpointVirtualHostedStyle(t *testing.T) {
	cfg := config.MinIOConfig{
		Endpoint:  "s3.us-west-2.amazonaws.com",
		AccessKey: "fixture-access",
		SecretKey: "fixture-secret",
		Bucket:    "example-media-bucket",
		Region:    "us-west-2",
		UseSSL:    true,
	}

	core, err := infra.NewMinIOPresignerWithEndpoint(cfg, "s3.us-west-2.amazonaws.com", false)
	require.NoError(t, err)

	signer := media.NewS3DownloadURLSigner(core)
	signedURL, _, err := signer.SignDownloadURL(context.Background(), cfg.Bucket, "private/file-id", time.Hour)
	require.NoError(t, err)

	parsed, err := url.Parse(signedURL)
	require.NoError(t, err)
	require.Contains(t, parsed.Host, "example-media-bucket.s3")
	require.Contains(t, parsed.Host, "us-west-2.amazonaws.com")
	require.Equal(t, "/private/file-id", parsed.Path)
	require.NotEmpty(t, parsed.Query().Get("X-Amz-Signature"))
}
