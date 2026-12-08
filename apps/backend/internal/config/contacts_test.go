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
	if cfg.ContactsPollInterval != 120*time.Second || cfg.OwnerNumber != "+31638325884" || cfg.MessagesMax != 25000 {
		t.Errorf("defaults: %v %q %d", cfg.ContactsPollInterval, cfg.OwnerNumber, cfg.MessagesMax)
	}
	t.Setenv("KBASE_MESSAGES_MAX", "1000")
	if cfg = FromEnv(); cfg.MessagesMax != 1000 {
		t.Errorf("custom cap: %d", cfg.MessagesMax)
	}
	t.Setenv("KBASE_CONTACTS_POLL_SECONDS", "0")
	t.Setenv("KBASE_OWNER_NUMBER", "+31611111111")
	cfg = FromEnv()
	if cfg.ContactsPollInterval != 0 || cfg.OwnerNumber != "+31611111111" {
		t.Errorf("custom: %v %q", cfg.ContactsPollInterval, cfg.OwnerNumber)
	}
}
