package media

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestBaseURLPublicURLBuilder(t *testing.T) {
	builder := NewBaseURLPublicURLBuilder("https://media.example.com/")

	require.Equal(t, "https://media.example.com/public/file-id", builder.PublicURL("/public/file-id"))
}

func TestCloudFrontDownloadURLSigner(t *testing.T) {
	privateKeyPEM := testRSAPrivateKeyPEM(t)
	signer, err := NewCloudFrontDownloadURLSigner("https://media.example.com", "K123456789", privateKeyPEM)
	require.NoError(t, err)

	signedURL, expiresAt, err := signer.SignDownloadURL(context.Background(), "ignored", "private/file-id", time.Hour)
	require.NoError(t, err)
	require.Greater(t, expiresAt, time.Now().UnixMilli())

	parsed, err := url.Parse(signedURL)
	require.NoError(t, err)
	require.Equal(t, "media.example.com", parsed.Host)
	require.Equal(t, "/private/file-id", parsed.Path)
	require.NotEmpty(t, parsed.Query().Get("Expires"))
	require.NotEmpty(t, parsed.Query().Get("Signature"))
	require.Equal(t, "K123456789", parsed.Query().Get("Key-Pair-Id"))
}

func TestCloudFrontDownloadURLSignerExpandsEnvReference(t *testing.T) {
	privateKeyPEM := strings.ReplaceAll(testRSAPrivateKeyPEM(t), "\n", `\n`)
	t.Setenv("TEST_CLOUDFRONT_PRIVATE_KEY", privateKeyPEM)

	signer, err := NewCloudFrontDownloadURLSigner("https://media.example.com", "K123456789", "${TEST_CLOUDFRONT_PRIVATE_KEY}")
	require.NoError(t, err)
	require.NotNil(t, signer)
}

func testRSAPrivateKeyPEM(t *testing.T) string {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	block := &pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	}
	return string(pem.EncodeToMemory(block))
}
