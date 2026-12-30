package infra

import (
	"context"
	"fmt"
	"github.com/kerynex/kerynex-x/kxlog"

	"github.com/kerynex/kerynex-server/internal/config"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"go.uber.org/zap"
)

// NewMinIO creates a MinIO / S3-compatible client with low-level API access.
// When AccessKey is empty, it uses IAM credentials (for AWS ECS/EC2).
func NewMinIO(cfg config.MinIOConfig) (*minio.Core, error) {
	return newMinIOClient(cfg.Endpoint, cfg)
}

// NewMinIOPresignerWithEndpoint creates a presign client for a client-facing endpoint.
func NewMinIOPresignerWithEndpoint(cfg config.MinIOConfig, presignEndpoint string, forcePathStyle bool) (*minio.Core, error) {
	endpoint := cfg.Endpoint
	if presignEndpoint != "" {
		endpoint = presignEndpoint
	}

	var creds *credentials.Credentials
	if cfg.AccessKey != "" {
		creds = credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, "")
	} else {
		creds = credentials.NewIAM("")
	}

	region := cfg.Region
	if region == "" {
		region = "us-east-1"
	}

	bucketLookup := minio.BucketLookupAuto
	if forcePathStyle {
		bucketLookup = minio.BucketLookupPath
	}

	client, err := minio.New(endpoint, &minio.Options{
		Creds:        creds,
		Secure:       cfg.UseSSL,
		Region:       region,
		BucketLookup: bucketLookup,
	})
	if err != nil {
		return nil, fmt.Errorf("create presign client (%s): %w", endpoint, err)
	}
	return &minio.Core{Client: client}, nil
}

func newMinIOClient(endpoint string, cfg config.MinIOConfig) (*minio.Core, error) {
	var creds *credentials.Credentials
	if cfg.AccessKey != "" {
		creds = credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, "")
	} else {
		creds = credentials.NewIAM("")
	}
	client, err := minio.New(endpoint, &minio.Options{
		Creds:  creds,
		Secure: cfg.UseSSL,
		Region: cfg.Region,
	})
	if err != nil {
		return nil, fmt.Errorf("connect minio (%s): %w", endpoint, err)
	}
	return &minio.Core{Client: client}, nil
}

// EnsureBucket creates the bucket if it does not exist.
func EnsureBucket(ctx context.Context, client *minio.Core, bucket string) error {
	exists, err := client.BucketExists(ctx, bucket)
	if err != nil {
		return fmt.Errorf("check bucket: %w", err)
	}
	if exists {
		return nil
	}
	if err := client.MakeBucket(ctx, bucket, minio.MakeBucketOptions{}); err != nil {
		return fmt.Errorf("create bucket: %w", err)
	}
	kxlog.Info("created minio bucket", zap.String("bucket", bucket))
	return nil
}
