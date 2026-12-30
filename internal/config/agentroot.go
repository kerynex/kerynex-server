package config

import (
	"fmt"

	"github.com/kerynex/kerynex-x/agentic/llmconfig"
	"github.com/kerynex/kerynex-x/kxconfig"
)

// AgentRootConfig is the top-level configuration for the AgentRoot process.
type AgentRootConfig struct {
	Listen    kxconfig.ListenConfig `yaml:"listen"`
	Platform  PlatformConnectConfig `yaml:"platform"`
	API       APIConnectConfig      `yaml:"api"`
	Token     string                `yaml:"token"`
	SecretKey string                `yaml:"secret_key"`
	LLM       llmconfig.Config      `yaml:"llm"`
	Log       kxconfig.LogConfig    `yaml:"log"`

	// LLMModel is the logical model name from LLM.Models (default: "default").
	LLMModel string `yaml:"llm_model"`
	// LLMTemperature controls randomness. nil = use engine default.
	LLMTemperature *float64 `yaml:"llm_temperature"`
	// LLMMaxOutputTokens limits the response length.
	LLMMaxOutputTokens int `yaml:"llm_max_output_tokens"`
	// LLMMaxSteps limits the number of tool-call rounds.
	LLMMaxSteps int `yaml:"llm_max_steps"`

	// GatewayWSURL overrides the WebSocket gateway URL discovered from the server.
	// When empty, the URL is auto-discovered via GetClientConfig RPC.
	GatewayWSURL string `yaml:"gateway_ws_url"`
}

// SetDefaults implements Config.
func (c *AgentRootConfig) SetDefaults() {
	if c.Listen.Port == 0 {
		c.Listen.Port = 9100
	}
	if c.Platform.Addr == "" {
		c.Platform.Addr = "localhost:9090"
	}
	if c.API.Addr == "" {
		c.API.Addr = "http://localhost:8080"
	}
	c.LLM.SetDefaults()
	if c.LLMModel == "" {
		c.LLMModel = "default"
	}
	if c.LLMMaxOutputTokens == 0 {
		c.LLMMaxOutputTokens = 256
	}
	if c.LLMMaxSteps == 0 {
		c.LLMMaxSteps = 10
	}
}

// PlatformConnectConfig holds the Agent Platform interservice gRPC connection settings
// used for agent registration and command management.
type PlatformConnectConfig struct {
	Addr string             `yaml:"addr"`
	TLS  kxconfig.TLSConfig `yaml:"tls"`
}

// APIConnectConfig holds the Kerynex HTTP API address (Connect RPC + WebSocket).
type APIConnectConfig struct {
	Addr string `yaml:"addr"`
}

// Validate checks that all required AgentRoot fields are set.
func (c *AgentRootConfig) Validate() error {
	if c.Token == "" {
		return fmt.Errorf("token is required (env: AGENTROOT_TOKEN)")
	}
	if c.SecretKey == "" {
		return fmt.Errorf("secret_key is required")
	}
	if err := c.LLM.Validate(); err != nil {
		return fmt.Errorf("llm: %w", err)
	}
	return nil
}
