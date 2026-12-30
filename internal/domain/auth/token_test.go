package auth

import (
	"strings"
	"testing"
)

func TestGenerateAccessToken(t *testing.T) {
	token, hash, err := GenerateAccessToken()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.HasPrefix(token, "kxs_") {
		t.Errorf("access token should have kxs_ prefix, got %q", token)
	}
	if hash == "" {
		t.Error("hash should not be empty")
	}
	if hash != HashToken(token) {
		t.Error("hash should match HashToken(token)")
	}
}

func TestGenerateRefreshToken(t *testing.T) {
	token, hash, err := GenerateRefreshToken()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.HasPrefix(token, "kxr_") {
		t.Errorf("refresh token should have kxr_ prefix, got %q", token)
	}
	if hash == "" {
		t.Error("hash should not be empty")
	}
}

func TestTokenUniqueness(t *testing.T) {
	t1, _, _ := GenerateAccessToken()
	t2, _, _ := GenerateAccessToken()
	if t1 == t2 {
		t.Error("two generated tokens should not be equal")
	}
}

func TestHashTokenDeterministic(t *testing.T) {
	token := "kxs_test_token_value" //nolint:gosec // test fixture, not a real credential
	h1 := HashToken(token)
	h2 := HashToken(token)
	if h1 != h2 {
		t.Error("HashToken should be deterministic")
	}
}

func TestSessionKey(t *testing.T) {
	got := SessionKey("abc123")
	if got != "session:abc123" {
		t.Errorf("expected session:abc123, got %s", got)
	}
}

func TestRefreshKey(t *testing.T) {
	got := RefreshKey("abc123")
	if got != "refresh:abc123" {
		t.Errorf("expected refresh:abc123, got %s", got)
	}
}
