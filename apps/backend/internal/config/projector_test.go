package config

import (
	"testing"
	"time"
)

func TestProjectorIntervalDefaultAndOverride(t *testing.T) {
	t.Setenv("KBASE_PROJECTOR_INTERVAL_MS", "")
	if got := FromEnv().ProjectorInterval; got != 2*time.Second {
		t.Fatalf("default: %v", got)
	}
	t.Setenv("KBASE_PROJECTOR_INTERVAL_MS", "250")
	if got := FromEnv().ProjectorInterval; got != 250*time.Millisecond {
		t.Fatalf("override: %v", got)
	}
}
