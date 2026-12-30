package user

import "testing"

func TestIsReservedUsername(t *testing.T) {
	tests := []struct {
		name     string
		username string
		want     bool
	}{
		// Short names (< 5 chars) are reserved.
		{"too_short_1", "a", true},
		{"too_short_2", "ab", true},
		{"too_short_3", "abc", true},
		{"too_short_4", "john", true},

		// System prefixes.
		{"prefix_user", "user_12345", true},
		{"prefix_agent", "agent_bot", true},
		{"prefix_system", "system_task", true},
		{"prefix_admin", "admin_panel", true},
		{"prefix_bot", "bot_helper", true},
		{"prefix_kerynex", "kerynex_official", true},
		{"prefix_test", "test_account", true},

		// Exact blocklist.
		{"exact_admin", "admin", true},
		{"exact_google", "google", true},
		{"exact_telegram", "telegram", true},
		{"exact_login", "login", true},
		{"exact_official", "official", true},

		// Valid usernames (>= 5 chars, not in blocklist).
		{"valid_5char", "james", false},
		{"valid_normal", "sampleuser", false},
		{"valid_with_numbers", "cool_dev42", false},
		{"valid_longer", "my_awesome_project", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := IsReservedUsername(tt.username)
			if got != tt.want {
				t.Errorf("IsReservedUsername(%q) = %v, want %v", tt.username, got, tt.want)
			}
		})
	}
}
