package plugin

import (
	"errors"
	"strings"
	"testing"

	"github.com/nicolasbonnici/gorest/config"
)

type testConfig struct {
	MaxDepth      int      `json:"max_depth"`
	AllowedTypes  []string `json:"allowed_types"`
	Limit         int      `json:"pagination_limit"`
	defaultsSet   bool
	validateCalls int
}

func (c *testConfig) SetDefaults() {
	c.MaxDepth = 5
	c.Limit = 25
	c.defaultsSet = true
}

func (c *testConfig) Validate() error {
	c.validateCalls++
	if c.MaxDepth > 20 {
		return errors.New("max_depth must be at most 20")
	}
	return nil
}

func TestDecodeConfig_TypedValuesAndEnv(t *testing.T) {
	appCfg := &config.Config{}
	deps := map[string]Plugin{}
	cfg, env, err := DecodeConfig[testConfig](map[string]any{
		"max_depth":              7,
		"allowed_types":          []any{"post", "page"},
		ConfigKeyAppConfig:       appCfg,
		ConfigKeyDependencies:    deps,
		ConfigKeyVersion:         "1.2.3",
		"plugin_registry":        NewPluginRegistry(),
		"auth_middleware_func":   func() {},
		ConfigKeyPaginationLimit: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxDepth != 7 || cfg.Limit != 10 || strings.Join(cfg.AllowedTypes, ",") != "post,page" {
		t.Errorf("decoded %+v", cfg)
	}
	if !cfg.defaultsSet || cfg.validateCalls != 1 {
		t.Errorf("SetDefaults and Validate must each run once: %+v", cfg)
	}
	if env.AppConfig != appCfg || env.Version != "1.2.3" || env.Deps == nil {
		t.Errorf("env not extracted: %+v", env)
	}
}

func TestDecodeConfig_KeepsDefaultsForMissingKeys(t *testing.T) {
	cfg, _, err := DecodeConfig[testConfig](map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxDepth != 5 || cfg.Limit != 25 {
		t.Errorf("defaults lost: %+v", cfg)
	}
}

func TestDecodeConfig_WrongTypeIsAnError(t *testing.T) {
	_, _, err := DecodeConfig[testConfig](map[string]any{"max_depth": "five"})
	if err == nil || !strings.Contains(err.Error(), "max_depth") {
		t.Fatalf("a string for an int must fail and name the key, got %v", err)
	}
}

func TestDecodeConfig_RunsValidate(t *testing.T) {
	_, _, err := DecodeConfig[testConfig](map[string]any{"max_depth": 50})
	if err == nil || !strings.Contains(err.Error(), "at most 20") {
		t.Fatalf("expected the validation error, got %v", err)
	}
}
