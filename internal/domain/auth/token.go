package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"github.com/kerynex/kerynex-server/internal/session"
)

const (
	// Token prefixes.
	accessTokenPrefix  = "kxs_"
	refreshTokenPrefix = "kxr_"

	// Raw random bytes before base64 encoding.
	tokenRawBytes = 32

	// Redis key prefixes

	refreshKeyPrefix = "refresh:"
)

// GenerateAccessToken creates a new access token with the kxs_ prefix.
func GenerateAccessToken() (token string, hash string, err error) {
	return generateToken(accessTokenPrefix)
}

// GenerateRefreshToken creates a new refresh token with the kxr_ prefix.
func GenerateRefreshToken() (token string, hash string, err error) {
	return generateToken(refreshTokenPrefix)
}

// HashToken computes the SHA-256 hex digest of a token string.
// Used to derive Redis keys without storing the raw token.
func HashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return fmt.Sprintf("%x", h)
}

// SessionKey returns the Redis key for an access token session.
func SessionKey(tokenHash string) string {
	return session.Key(tokenHash)
}

// RefreshKey returns the Redis key for a refresh token session.
func RefreshKey(tokenHash string) string {
	return refreshKeyPrefix + tokenHash
}

// generateToken creates a prefixed token and its SHA-256 hash.
func generateToken(prefix string) (token string, hash string, err error) {
	raw := make([]byte, tokenRawBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", "", fmt.Errorf("generate random bytes: %w", err)
	}
	token = prefix + base64.RawURLEncoding.EncodeToString(raw)
	hash = HashToken(token)
	return token, hash, nil
}
