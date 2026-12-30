package auth

import "testing"

func TestHashAndCheckPassword(t *testing.T) {
	pw := "TestPass123"
	hash, err := HashPassword(pw, 4) // low cost for test speed
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if err := CheckPassword(hash, pw); err != nil {
		t.Errorf("check should pass: %v", err)
	}
	if err := CheckPassword(hash, "wrong"); err == nil {
		t.Error("check should fail for wrong password")
	}
}

func TestValidatePasswordStrength(t *testing.T) {
	tests := []struct {
		pw string
		ok bool
	}{
		{"Ab1", false},          // too short
		{"abcdefgh", false},     // no upper, no digit
		{"ABCDEFGH", false},     // no lower, no digit
		{"12345678", false},     // no upper, no lower
		{"Abcdefg1", true},      // valid
		{"Password123", true},   // valid
		{"aB1!@#$%^&*()", true}, // valid with symbols
	}
	for _, tt := range tests {
		err := ValidatePasswordStrength(tt.pw)
		if tt.ok && err != nil {
			t.Errorf("ValidatePasswordStrength(%q) should pass, got: %v", tt.pw, err)
		}
		if !tt.ok && err == nil {
			t.Errorf("ValidatePasswordStrength(%q) should fail", tt.pw)
		}
	}
}
