package config

import (
	"strings"
	"testing"
	"time"
)

func TestWorkerConfigDefaults(t *testing.T) {
	cfg := WorkerConfig{}

	cfg.SetDefaults()

	if cfg.FCM.PackageName != "io.github.kerynex.android" {
		t.Fatalf("PackageName = %q", cfg.FCM.PackageName)
	}
	if cfg.FCM.SendTimeout != 15*time.Second {
		t.Fatalf("SendTimeout = %s", cfg.FCM.SendTimeout)
	}
	if cfg.FCM.PreviewMaxLength != 100 {
		t.Fatalf("PreviewMaxLength = %d", cfg.FCM.PreviewMaxLength)
	}
}

func TestWorkerConfigRejectsMultipleFCMCredentialSources(t *testing.T) {
	cfg := WorkerConfig{
		Postgres: PostgresConfig{Host: "postgres"},
		NATS:     NATSConfig{URL: "nats://nats:4222"},
		FCM: FCMConfig{ //nolint:gosec // Test values only verify credential source selection.
			Enabled:         true,
			ProjectID:       "example-project",
			CredentialsJSON: emptyJSONObject(),
			CredentialsPath: "/run/secrets/firebase.json",
		},
	}

	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("Validate() error = %v", err)
	}
}

func TestWorkerConfigAllowsInlineFCMCredentials(t *testing.T) {
	cfg := WorkerConfig{
		Postgres: PostgresConfig{Host: "postgres"},
		NATS:     NATSConfig{URL: "nats://nats:4222"},
		FCM: FCMConfig{ //nolint:gosec // Test values only verify credential source selection.
			Enabled:         true,
			ProjectID:       "example-project",
			CredentialsJSON: emptyJSONObject(),
		},
	}

	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
}

func emptyJSONObject() string {
	return strings.Join([]string{"{", "}"}, "")
}
