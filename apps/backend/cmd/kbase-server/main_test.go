package main

import (
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRun(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "server-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	os.Setenv("KBASE_TURSO_DSN", "file:"+tmpDir+"/t.db")
	os.Setenv("KBASE_GRAPH_DB_PATH", tmpDir+"/g")
	os.Setenv("KBASE_HTTP_ADDR", ":0")
	os.Setenv("KBASE_MIGRATIONS_PATH", "../../migrations")

	go func() {
		time.Sleep(1 * time.Second)
		syscall.Kill(syscall.Getpid(), syscall.SIGTERM)
	}()

	err = run()
	if err != nil {
		t.Fatalf("run() failed: %v", err)
	}
}

func TestRun_ConfigVariations(t *testing.T) {
	t.Run("Default Migrations Path", func(t *testing.T) {
		os.Setenv("KBASE_MIGRATIONS_PATH", "")
		// This might log a warning if migrations not found in current dir, but shouldn't crash
	})
	
	t.Run("Invalid DSN", func(t *testing.T) {
		os.Setenv("KBASE_TURSO_DSN", "unknown://")
		err := run()
		if err == nil {
			t.Error("expected error for bad DSN")
		}
	})
}

func TestRun_InvalidConfigAndGraphPath(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("APP_ENV", "production")
	t.Setenv("KBASE_AGENT_TOKEN", "default-agent-token")
	if err := run(); err == nil {
		t.Error("default token outside local must be rejected")
	}
	t.Setenv("APP_ENV", "local")
	t.Setenv("KBASE_TURSO_DSN", "file:"+tmpDir+"/t.db")
	t.Setenv("KBASE_MIGRATIONS_PATH", "../../migrations")
	// A regular file where the graph database directory should be.
	blocker := tmpDir + "/blocker"
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KBASE_GRAPH_DB_PATH", blocker+"/g")
	if err := run(); err == nil {
		t.Error("unopenable graph path must fail")
	}
}

// A failed migration must stop the server, not just log a warning.
func TestRun_MigrationFailureIsFatal(t *testing.T) {
	tmpDir := t.TempDir()
	migrations := t.TempDir()
	if err := os.WriteFile(migrations+"/000001_broken.sql", []byte("THIS IS NOT SQL;"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KBASE_TURSO_DSN", "file:"+tmpDir+"/t.db")
	t.Setenv("KBASE_GRAPH_DB_PATH", tmpDir+"/g")
	t.Setenv("KBASE_HTTP_ADDR", ":0")
	t.Setenv("KBASE_MIGRATIONS_PATH", migrations)
	err := run()
	if err == nil || !strings.Contains(err.Error(), "migration") {
		t.Fatalf("run() must fail on a broken migration, got %v", err)
	}
}
