package config

import (
	"os"
	"testing"

	"github.com/kerynex/kerynex-x/kxconfig"
)

func TestServerTemplateDefaults(t *testing.T) {
	// Read the published template without a developer's local overrides.
	data, err := os.ReadFile("../../configs/server.docker.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var cfg ServerConfig
	if err := kxconfig.Load(t.Context(), &cfg, kxconfig.NewStaticSource(data, kxconfig.FormatYAML)); err != nil {
		t.Fatal("invalid server template")
	}
	if cfg.Postgres.Password != "" || cfg.MinIO.AccessKey != "" || cfg.MinIO.SecretKey != "" {
		t.Error("the server template must not include credentials")
	}
	if cfg.Auth.DevFixedCode != "" || cfg.RateLimit.Disabled {
		t.Error("the server template must use random codes and enable rate limits")
	}
}

func TestAgentRootPartialOverlay(t *testing.T) {
	data, err := os.ReadFile("../../configs/agentroot.docker.yaml")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	if err := root.WriteFile("agentroot.yaml", data, 0o600); err != nil {
		t.Fatal(err)
	}
	const overlay = `token: test-only
secret_key: test-only
llm:
  providers:
    default:
      base_url: http://localhost:8123/v1
  models:
    default:
      model: local-model
`
	if err := root.WriteFile("agentroot.local.yaml", []byte(overlay), 0o600); err != nil {
		t.Fatal(err)
	}
	var cfg AgentRootConfig
	if err := kxconfig.Load(t.Context(), &cfg, kxconfig.NewFileSource(dir+"/agentroot.yaml")); err != nil {
		t.Fatal(err)
	}
	provider := cfg.LLM.Providers["default"]
	if provider.Provider != "openai" || provider.BaseURL != "http://localhost:8123/v1" {
		t.Error("partial override lost the backend type or endpoint")
	}
	model := cfg.LLM.Models["default"]
	if model.Provider != "default" || model.Model != "local-model" {
		t.Error("partial override lost the model binding")
	}
}

func TestMediaSwitch(t *testing.T) {
	data, err := os.ReadFile("../../configs/server.docker.yaml")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	if err = root.WriteFile("server.yaml", data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		overlay         string
		enabled, ensure bool
	}{
		{"minio:\n  ensure_bucket: false\n", true, false},
		{"media:\n  enabled: false\n", false, true},
	} {
		if err = root.WriteFile("server.local.yaml", []byte(tc.overlay), 0600); err != nil {
			t.Fatal(err)
		}
		var cfg ServerConfig
		if err = kxconfig.Load(t.Context(), &cfg, kxconfig.NewFileSource(dir+"/server.yaml")); err != nil {
			t.Fatal(err)
		}
		if cfg.Media.IsEnabled() != tc.enabled || cfg.MinIO.EnsureBucketEnabled() != tc.ensure {
			t.Fatalf("incorrect flags for %s", tc.overlay)
		}
		cfg.MinIO = MinIOConfig{}
		if (cfg.Validate() != nil) != tc.enabled {
			t.Fatal("unexpected S3 requirement")
		}
	}
	if !(MediaConfig{}).IsEnabled() {
		t.Fatal("media must remain enabled by default")
	}
}
