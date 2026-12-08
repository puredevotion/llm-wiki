package config

import (
	"os"
	"reflect"
	"testing"
	"time"
)

func TestHASyncConfig(t *testing.T) {
	t.Setenv("APP_ENV", "local")
	t.Setenv("KBASE_HA_SYNC_INTERVAL_SECONDS", "")
	t.Setenv("KBASE_HA_TODO_LISTS", "")
	t.Setenv("KBASE_HA_CALENDARS", "")
	os.Unsetenv("KBASE_HA_TODO_LISTS") // unset (restored by t.Setenv's cleanup): the defaults apply
	os.Unsetenv("KBASE_HA_CALENDARS")
	cfg := FromEnv()
	if cfg.HASyncInterval != 300*time.Second {
		t.Errorf("default interval: %v", cfg.HASyncInterval)
	}
	if !reflect.DeepEqual(cfg.HATodoLists, []string{"todo.house_tasks"}) || !reflect.DeepEqual(cfg.HACalendars, []string{"calendar.house_duties"}) {
		t.Errorf("defaults: %v %v", cfg.HATodoLists, cfg.HACalendars)
	}
	t.Setenv("KBASE_HA_SYNC_INTERVAL_SECONDS", "60")
	t.Setenv("KBASE_HA_TODO_LISTS", " todo.a, todo.b ,,")
	t.Setenv("KBASE_HA_CALENDARS", "calendar.x")
	cfg = FromEnv()
	if cfg.HASyncInterval != time.Minute || !reflect.DeepEqual(cfg.HATodoLists, []string{"todo.a", "todo.b"}) || !reflect.DeepEqual(cfg.HACalendars, []string{"calendar.x"}) {
		t.Errorf("custom: %v %v %v", cfg.HASyncInterval, cfg.HATodoLists, cfg.HACalendars)
	}
}

// The sync can be turned off: an interval of 0 disables it, and an entity list set to empty means
// no entities (only an unset variable gets the default).
func TestHASyncCanBeDisabled(t *testing.T) {
	t.Setenv("APP_ENV", "local")
	t.Setenv("KBASE_HA_SYNC_INTERVAL_SECONDS", "0")
	t.Setenv("KBASE_HA_TODO_LISTS", "")
	t.Setenv("KBASE_HA_CALENDARS", " ")
	cfg := FromEnv()
	if cfg.HASyncInterval != 0 {
		t.Errorf("interval 0 must disable the sync: %v", cfg.HASyncInterval)
	}
	if len(cfg.HATodoLists) != 0 || len(cfg.HACalendars) != 0 {
		t.Errorf("empty lists must stay empty: %v %v", cfg.HATodoLists, cfg.HACalendars)
	}
	t.Setenv("KBASE_HA_SYNC_INTERVAL_SECONDS", "junk")
	if got := FromEnv().HASyncInterval; got != 300*time.Second {
		t.Errorf("unparsable interval falls back to the default: %v", got)
	}
}
