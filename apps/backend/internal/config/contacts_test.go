package config

import (
	"testing"
	"time"
)

func TestContactsConfig(t *testing.T) {
	t.Setenv("APP_ENV", "local")
	t.Setenv("KBASE_CONTACTS_POLL_SECONDS", "")
	t.Setenv("KBASE_OWNER_NUMBER", "")
	cfg := FromEnv()
	if cfg.ContactsPollInterval != 120*time.Second || cfg.OwnerNumber != "+31638325884" {
		t.Errorf("defaults: %v %q", cfg.ContactsPollInterval, cfg.OwnerNumber)
	}
	t.Setenv("KBASE_CONTACTS_POLL_SECONDS", "0")
	t.Setenv("KBASE_OWNER_NUMBER", "+31611111111")
	cfg = FromEnv()
	if cfg.ContactsPollInterval != 0 || cfg.OwnerNumber != "+31611111111" {
		t.Errorf("custom: %v %q", cfg.ContactsPollInterval, cfg.OwnerNumber)
	}
}
