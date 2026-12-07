package config

import (
	"os"
	"testing"
)

func TestFromEnv(t *testing.T) {
	t.Run("Default Values", func(t *testing.T) {
		os.Setenv("APP_ENV", "")
		cfg := FromEnv()
		if cfg.AppEnv != "local" {
			t.Errorf("expected local, got %s", cfg.AppEnv)
		}
	})

	t.Run("Custom Environment", func(t *testing.T) {
		os.Setenv("APP_ENV", "staging")
		cfg := FromEnv()
		if cfg.AppEnv != "staging" {
			t.Errorf("expected staging, got %s", cfg.AppEnv)
		}
	})

	t.Run("Load Dotenv", func(t *testing.T) {
		// Create a temporary .env.test file
		os.WriteFile(".env.test", []byte("KBASE_HTTP_ADDR=:9999\n"), 0644)
		defer os.Remove(".env.test")

		os.Setenv("APP_ENV", "test")
		cfg := FromEnv()
		if cfg.HTTPAddr != ":9999" {
			t.Errorf("expected :9999 from .env.test, got %s", cfg.HTTPAddr)
		}
	})

	t.Run("No .env files", func(t *testing.T) {
		// Ensure no .env or .env.local exist in current dir
		os.Setenv("APP_ENV", "nonexistent")
		_ = FromEnv()
		// Should log and return default config
	})
}

func TestGraphResourceDefaults(t *testing.T) {
	for _, k := range []string{"KBASE_GRAPH_BUFFER_MB", "KBASE_GRAPH_MAX_THREADS", "KBASE_GRAPH_MAX_DB_MB"} {
		os.Unsetenv(k)
	}
	os.Setenv("APP_ENV", "nonexistent")
	cfg := FromEnv()
	if cfg.GraphBufferPoolBytes != 128<<20 {
		t.Errorf("buffer pool default = %d, want 128MiB", cfg.GraphBufferPoolBytes)
	}
	if cfg.GraphMaxThreads != 2 {
		t.Errorf("threads default = %d, want 2", cfg.GraphMaxThreads)
	}
	if cfg.GraphMaxDBBytes != 2<<30 {
		t.Errorf("max db default = %d, want 2GiB", cfg.GraphMaxDBBytes)
	}
}

func TestGraphResourceOverrides(t *testing.T) {
	os.Setenv("APP_ENV", "nonexistent")
	t.Setenv("KBASE_GRAPH_BUFFER_MB", "64")
	t.Setenv("KBASE_GRAPH_MAX_THREADS", "1")
	t.Setenv("KBASE_GRAPH_MAX_DB_MB", "512")
	cfg := FromEnv()
	if cfg.GraphBufferPoolBytes != 64<<20 || cfg.GraphMaxThreads != 1 || cfg.GraphMaxDBBytes != 512<<20 {
		t.Errorf("overrides not applied: %+v", cfg)
	}
	t.Setenv("KBASE_GRAPH_BUFFER_MB", "garbage")
	if got := FromEnv().GraphBufferPoolBytes; got != 128<<20 {
		t.Errorf("invalid value should fall back to default, got %d", got)
	}
}

func TestValidate(t *testing.T) {
	cases := []struct {
		name    string
		cfg     Config
		wantErr bool
	}{
		{"local allows default token", Config{AppEnv: "local", AgentToken: DefaultAgentToken}, false},
		{"prod rejects default token", Config{AppEnv: "production", AgentToken: DefaultAgentToken}, true},
		{"prod rejects empty token", Config{AppEnv: "production", AgentToken: ""}, true},
		{"prod accepts real token", Config{AppEnv: "production", AgentToken: "a-long-random-token"}, false},
	}
	for _, c := range cases {
		if err := c.cfg.Validate(); (err != nil) != c.wantErr {
			t.Errorf("%s: err=%v wantErr=%v", c.name, err, c.wantErr)
		}
	}
}

func TestHumanBootstrapToken(t *testing.T) {
	os.Setenv("APP_ENV", "nonexistent")
	t.Setenv("KBASE_HUMAN_TOKEN", "owner-secret")
	if got := FromEnv().HumanToken; got != "owner-secret" {
		t.Fatalf("KBASE_HUMAN_TOKEN not read: %q", got)
	}
	cases := []struct {
		cfg  Config
		want string
	}{
		{Config{AgentToken: "a", HumanToken: ""}, ""},
		{Config{AgentToken: "a", HumanToken: DefaultAgentToken}, ""},
		{Config{AgentToken: "same", HumanToken: "same"}, ""},
		{Config{AgentToken: "a", HumanToken: "owner-secret"}, "owner-secret"},
	}
	for _, c := range cases {
		if got := c.cfg.HumanBootstrapToken(); got != c.want {
			t.Errorf("%+v: got %q want %q", c.cfg, got, c.want)
		}
	}
}

func TestHomeAssistantConfig(t *testing.T) {
	t.Setenv("KBASE_HA_URL", "")
	t.Setenv("KBASE_HA_TOKEN", "")
	cfg := FromEnv()
	if cfg.HAConfigured() {
		t.Error("must not be configured without env")
	}
	t.Setenv("KBASE_HA_URL", "http://192.168.178.221:8123")
	if FromEnv().HAConfigured() {
		t.Error("url without token must not count as configured")
	}
	t.Setenv("KBASE_HA_TOKEN", "tok")
	cfg = FromEnv()
	if !cfg.HAConfigured() || cfg.HAURL != "http://192.168.178.221:8123" || cfg.HAToken != "tok" {
		t.Errorf("cfg = %+v", cfg)
	}
}
