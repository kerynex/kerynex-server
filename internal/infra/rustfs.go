package infra

import (
	"context"
	"errors"

	"github.com/minio/minio-go/v7"
)

// Only the dedicated loopback store supports managed anonymous avatar reads.
// No list, write, staging or message object permissions are granted.
func EnsureSingleHostAvatars(ctx context.Context, mc *minio.Core, bucket string) error {
	if mc.EndpointURL().Hostname() != "127.0.0.1" || bucket != "kerynex-media" {
		return errors.New("managed avatars require the dedicated local bucket")
	}
	const policy = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":["*"]},"Action":["s3:GetObject"],"Resource":["arn:aws:s3:::kerynex-media/public/*"]}]}`
	return mc.SetBucketPolicy(ctx, bucket, policy)
}
