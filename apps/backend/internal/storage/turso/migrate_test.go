package turso

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func newEmptyStore(t *testing.T) *Store {
	t.Helper()
	store, err := NewStore("file:" + filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func writeMigrations(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func appliedVersions(t *testing.T, s *Store) []string {
	t.Helper()
	rows, err := s.db.Query("SELECT version FROM schema_migrations ORDER BY version")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	return out
}

func hasTable(t *testing.T, s *Store, name string) bool {
	t.Helper()
	ok, err := s.tableExists(context.Background(), s.db, name)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestMigrateDirFreshDatabaseRunsEachFileOnceInOrder(t *testing.T) {
	s := newEmptyStore(t)
	// Not idempotent on purpose: a second execution would fail.
	dir := writeMigrations(t, map[string]string{
		"000002_b.sql": "CREATE TABLE b (x TEXT); INSERT INTO b SELECT x FROM a;",
		"000001_a.sql": "CREATE TABLE a (x TEXT); INSERT INTO a VALUES ('1');",
	})
	ctx := context.Background()
	if err := s.MigrateDir(ctx, dir); err != nil {
		t.Fatal(err)
	}
	if err := s.MigrateDir(ctx, dir); err != nil {
		t.Fatalf("second run must be a no-op: %v", err)
	}
	if got := appliedVersions(t, s); !reflect.DeepEqual(got, []string{"000001", "000002"}) {
		t.Fatalf("versions: %v", got)
	}
	var n int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM b").Scan(&n); err != nil || n != 1 {
		t.Fatalf("b rows: %d %v", n, err)
	}
}

func TestMigrateDirStopsAndRollsBackOnError(t *testing.T) {
	s := newEmptyStore(t)
	dir := writeMigrations(t, map[string]string{
		"000001_a.sql": "CREATE TABLE a (x TEXT);",
		"000002_b.sql": "CREATE TABLE b (x TEXT); THIS IS NOT SQL;",
		"000003_c.sql": "CREATE TABLE c (x TEXT);",
	})
	err := s.MigrateDir(context.Background(), dir)
	if err == nil {
		t.Fatal("broken migration must fail")
	}
	if got := appliedVersions(t, s); !reflect.DeepEqual(got, []string{"000001"}) {
		t.Fatalf("only 000001 may be recorded: %v", got)
	}
	if hasTable(t, s, "b") {
		t.Error("failed migration must be rolled back")
	}
	if hasTable(t, s, "c") {
		t.Error("migrations after a failure must not run")
	}
}

// The production database was migrated by the old runner, which re-ran every
// file on each start and kept no record. On first run the new runner must
// adopt it: record 000001 and 000002 without executing them, then apply
// anything newer.
func TestMigrateDirAdoptsLegacyDatabase(t *testing.T) {
	s := newEmptyStore(t)
	ctx := context.Background()
	for _, f := range []string{"000001_initial.sql", "000002_agent_safety.sql"} {
		b, err := os.ReadFile(filepath.Join("../../../migrations", f))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Migrate(ctx, string(b)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec("INSERT INTO agents (id, name, token_hash, status, created_at) VALUES ('keep', 'keep', 'h', 'active', 'now')"); err != nil {
		t.Fatal(err)
	}
	// Legacy files that would fail if they were executed prove they are
	// recorded, not re-run.
	dir := writeMigrations(t, map[string]string{
		"000001_initial.sql":      "NOT EXECUTED;",
		"000002_agent_safety.sql": "NOT EXECUTED EITHER;",
		"000003_next.sql":         "CREATE TABLE next_one (x TEXT);",
	})
	if err := s.MigrateDir(ctx, dir); err != nil {
		t.Fatalf("adopt: %v", err)
	}
	if got := appliedVersions(t, s); !reflect.DeepEqual(got, []string{"000001", "000002", "000003"}) {
		t.Fatalf("versions: %v", got)
	}
	if !hasTable(t, s, "next_one") {
		t.Error("newer migration must run after adoption")
	}
	var n int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM agents WHERE id = 'keep'").Scan(&n); err != nil || n != 1 {
		t.Fatalf("existing data must survive: %d %v", n, err)
	}
}

// A legacy database that only ever saw 000001 (before the agent tables were
// added) gets 000002 executed, not just recorded.
func TestMigrateDirAdoptsPartialLegacyDatabase(t *testing.T) {
	store, cleanup := setupTestDB(t) // applies 000001 the old way
	defer cleanup()
	if err := store.MigrateDir(context.Background(), "../../../migrations"); err != nil {
		t.Fatal(err)
	}
	if !hasTable(t, store, "agents") || !hasTable(t, store, "audit_log") {
		t.Fatal("000002 must have been executed")
	}
	got := appliedVersions(t, store)
	if len(got) < 2 || got[0] != "000001" || got[1] != "000002" {
		t.Fatalf("versions: %v", got)
	}
}

func TestMigrateDirRealMigrationsOnFreshDatabase(t *testing.T) {
	s := newEmptyStore(t)
	if err := s.MigrateDir(context.Background(), "../../../migrations"); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob("../../../migrations/*.sql")
	if got := appliedVersions(t, s); len(got) != len(files) {
		t.Fatalf("versions %v for %d files", got, len(files))
	}
}

// Upgrading the production shape (000001+000002 applied the old way, agents
// present) with the real files keeps existing agents as machines.
func TestMigrateDirUpgradeKeepsAgentsAsMachines(t *testing.T) {
	s := newEmptyStore(t)
	ctx := context.Background()
	for _, f := range []string{"000001_initial.sql", "000002_agent_safety.sql"} {
		b, _ := os.ReadFile(filepath.Join("../../../migrations", f))
		if err := s.Migrate(ctx, string(b)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec("INSERT INTO agents (id, name, token_hash, status, created_at) VALUES ('old', 'old', 'h', 'active', '2026-01-01T00:00:00.000000000Z')"); err != nil {
		t.Fatal(err)
	}
	if err := s.MigrateDir(ctx, "../../../migrations"); err != nil {
		t.Fatal(err)
	}
	a, err := s.Agents().FindByID(ctx, "old")
	if err != nil || a == nil || a.Kind != "machine" || a.CreatedBy != "" {
		t.Fatalf("upgraded agent: %+v %v", a, err)
	}
}

// File databases (production) run in WAL mode with a busy timeout, so a
// concurrent writer waits instead of failing with "database is locked"
// (which would make audit writes, and therefore gated calls, fail).
func TestFileDSNUsesWALAndBusyTimeout(t *testing.T) {
	for _, dsn := range []string{
		"file:" + filepath.Join(t.TempDir(), "w.db"),
		"file:" + filepath.Join(t.TempDir(), "w2.db") + "?cache=shared",
	} {
		s, err := NewStore(dsn)
		if err != nil {
			t.Fatal(err)
		}
		var mode string
		var timeout int
		if err := s.db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
			t.Errorf("%s: journal_mode = %q (%v), want wal", dsn, mode, err)
		}
		if err := s.db.QueryRow("PRAGMA busy_timeout").Scan(&timeout); err != nil || timeout < 5000 {
			t.Errorf("%s: busy_timeout = %d (%v), want >= 5000", dsn, timeout, err)
		}
		s.Close()
	}
	// Explicit settings in the DSN win.
	if got := sqliteDSN("x.db?_busy_timeout=100"); got != "x.db?_busy_timeout=100&_journal_mode=WAL" {
		t.Errorf("explicit busy timeout must be kept: %s", got)
	}
}

func TestMigrationVersion(t *testing.T) {
	for in, want := range map[string]string{
		"/x/000001_initial.sql": "000001",
		"000010.sql":            "000010",
		"abc_def.sql":           "abc",
	} {
		if got := migrationVersion(in); got != want {
			t.Errorf("%s: %s want %s", in, got, want)
		}
	}
}

func TestMigrateDirReadError(t *testing.T) {
	s := newEmptyStore(t)
	dir := t.TempDir()
	// A directory named like a migration cannot be read as a file.
	if err := os.Mkdir(filepath.Join(dir, "000001_dir.sql"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.MigrateDir(context.Background(), dir); err == nil {
		t.Error("unreadable migration must fail")
	}
	s.Close()
	if err := s.MigrateDir(context.Background(), writeMigrations(t, map[string]string{"000001_a.sql": "SELECT 1;"})); err == nil {
		t.Error(fmt.Sprint("closed db must fail"))
	}
}
