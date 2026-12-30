package media

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/feature/cloudfront/sign"
	"github.com/minio/minio-go/v7"
)

// PublicURLBuilder creates stable client-facing URLs for public media objects.
type PublicURLBuilder interface {
	PublicURL(objectKey string) string
}

// DownloadURLSigner creates temporary client-facing URLs for private media objects.
type DownloadURLSigner interface {
	SignDownloadURL(ctx context.Context, bucket, objectKey string, ttl time.Duration) (string, int64, error)
}

// BaseURLPublicURLBuilder joins a public base URL and an object key.
type BaseURLPublicURLBuilder struct {
	baseURL string
}

// NewBaseURLPublicURLBuilder creates a builder from a client-facing base URL.
func NewBaseURLPublicURLBuilder(baseURL string) *BaseURLPublicURLBuilder {
	return &BaseURLPublicURLBuilder{baseURL: strings.TrimRight(baseURL, "/")}
}

// PublicURL returns the public URL for objectKey.
func (b *BaseURLPublicURLBuilder) PublicURL(objectKey string) string {
	return b.baseURL + "/" + strings.TrimLeft(objectKey, "/")
}

// S3DownloadURLSigner signs S3-compatible GET object URLs.
type S3DownloadURLSigner struct {
	presigner *minio.Core
}

// NewS3DownloadURLSigner creates a signer backed by minio-go.
func NewS3DownloadURLSigner(presigner *minio.Core) *S3DownloadURLSigner {
	return &S3DownloadURLSigner{presigner: presigner}
}

// SignDownloadURL signs a private object URL.
func (s *S3DownloadURLSigner) SignDownloadURL(ctx context.Context, bucket, objectKey string, ttl time.Duration) (string, int64, error) {
	presigned, err := s.presigner.PresignedGetObject(ctx, bucket, objectKey, ttl, nil)
	if err != nil {
		return "", 0, fmt.Errorf("presign download: %w", err)
	}
	expiresAt := time.Now().Add(ttl).UnixMilli()
	return presigned.String(), expiresAt, nil
}

// CloudFrontDownloadURLSigner signs CloudFront URLs for private media.
type CloudFrontDownloadURLSigner struct {
	baseURL string
	signer  *sign.URLSigner
}

// NewCloudFrontDownloadURLSigner creates a CloudFront canned-policy URL signer.
func NewCloudFrontDownloadURLSigner(baseURL, keyPairID, privateKeyPEM string) (*CloudFrontDownloadURLSigner, error) {
	privateKeyPEM = expandEnvReference(privateKeyPEM)
	privateKey, err := sign.LoadPEMPrivKey(strings.NewReader(privateKeyPEM))
	if err != nil {
		return nil, fmt.Errorf("load cloudfront private key: %w", err)
	}
	return &CloudFrontDownloadURLSigner{
		baseURL: strings.TrimRight(baseURL, "/"),
		signer:  sign.NewURLSigner(keyPairID, privateKey),
	}, nil
}

// SignDownloadURL signs a CloudFront URL for objectKey.
func (s *CloudFrontDownloadURLSigner) SignDownloadURL(_ context.Context, _ string, objectKey string, ttl time.Duration) (string, int64, error) {
	expiresAt := time.Now().Add(ttl)
	rawURL := s.baseURL + "/" + strings.TrimLeft(objectKey, "/")
	signedURL, err := s.signer.Sign(rawURL, expiresAt)
	if err != nil {
		return "", 0, fmt.Errorf("sign cloudfront URL: %w", err)
	}
	return signedURL, expiresAt.UnixMilli(), nil
}

func expandEnvReference(value string) string {
	if strings.HasPrefix(value, "${") && strings.HasSuffix(value, "}") {
		value = os.Getenv(strings.TrimSuffix(strings.TrimPrefix(value, "${"), "}"))
	}
	return strings.ReplaceAll(value, `\n`, "\n")
}
