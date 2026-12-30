package auth

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// randomPhone mirrors the e2etest.RandomPhone implementation.
// Uses fixed valid Chinese mobile prefixes + random subscriber number.
func randomPhone() string {
	prefixes := []string{"138", "139", "150", "151", "152", "158", "159", "186", "187", "188"}
	prefix := prefixes[rand.IntN(len(prefixes))]   //nolint:gosec
	subscriber := rand.Int64N(90000000) + 10000000 //nolint:gosec
	return fmt.Sprintf("+86%s%08d", prefix, subscriber)
}

func TestValidatePhone_RandomPhone(t *testing.T) {
	// Generate 1000 random phones and verify all pass validation.
	for range 1000 {
		phone := randomPhone()
		err := validatePhone(phone)
		require.NoError(t, err, "phone %q should be valid", phone)
		// Verify format: +86 followed by exactly 11 digits.
		assert.Len(t, phone, 14, "phone %q should be +86 + 11 digits = 14 chars", phone) // "+86" (3) + 11 digits
	}
}

func TestValidatePhone_KnownGood(t *testing.T) {
	good := []string{
		"+12025550101",
		"+12025550102",
		"+12025550103",
		"+12025550104",
		"+12025550105",
	}
	for _, p := range good {
		assert.NoError(t, validatePhone(p), "phone %q should be valid", p)
	}
}

func TestValidatePhone_KnownBad(t *testing.T) {
	bad := []string{
		"2025550101",     // missing +86
		"+1234",           // too short
		"+86123456789012", // too long (12 digits)
		"not-a-phone",
		"",
	}
	for _, p := range bad {
		assert.Error(t, validatePhone(p), "phone %q should be invalid", p)
	}
}

func BenchmarkRandomPhone(b *testing.B) {
	for b.Loop() {
		_ = randomPhone()
	}
}

func BenchmarkValidatePhone(b *testing.B) {
	phones := make([]string, 100)
	for i := range phones {
		phones[i] = randomPhone()
	}
	b.ResetTimer()
	for b.Loop() {
		for _, p := range phones {
			_ = validatePhone(p)
		}
	}
}
