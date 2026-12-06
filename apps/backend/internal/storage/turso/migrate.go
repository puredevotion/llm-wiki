package turso

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// legacyMarkers maps the migrations applied by the old runner (which re-ran
// every file on each start and kept no record) to a table that only exists
// once that migration ran. They are used once, to adopt such a database.
var legacyMarkers = map[string]string{
	"000001": "actors",
	"000002": "agents",
}

type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Store) tableExists(ctx context.Context, q queryer, name string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", name).Scan(&n)
	return n > 0, err
}

// migrationVersion is the file name up to the first underscore, without the
// .sql extension ("000003_agent_kind.sql" -> "000003").
func migrationVersion(file string) string {
	base := strings.TrimSuffix(filepath.Base(file), ".sql")
	v, _, _ := strings.Cut(base, "_")
	return v
}

// MigrateDir applies every *.sql file in dir that is not yet recorded in
// schema_migrations, in name order, each in its own transaction together with
// its schema_migrations row. It stops at the first failure.
//
// A database migrated by the old runner has the legacy tables but no
// schema_migrations table; on the first run those legacy versions are
// recorded without being executed again.
func (s *Store) MigrateDir(ctx context.Context, dir string) error {
	files, err := filepath.Glob(filepath.Join(dir, "*.sql"))
	if err != nil {
		return err
	}
	sort.Strings(files)
	if err := s.ensureMigrationTable(ctx, files); err != nil {
		return err
	}
	applied, err := s.appliedMigrations(ctx)
	if err != nil {
		return err
	}
	for _, f := range files {
		v := migrationVersion(f)
		if applied[v] {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		if err := s.applyMigration(ctx, v, string(b)); err != nil {
			return fmt.Errorf("migrate %s: %w", filepath.Base(f), err)
		}
	}
	return nil
}

func (s *Store) ensureMigrationTable(ctx context.Context, files []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	exists, err := s.tableExists(ctx, tx, "schema_migrations")
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	if _, err := tx.ExecContext(ctx, "CREATE TABLE schema_migrations (version TEXT PRIMARY KEY, applied_at TEXT NOT NULL)"); err != nil {
		return err
	}
	now := fmtTS(time.Now())
	for _, f := range files {
		marker, legacy := legacyMarkers[migrationVersion(f)]
		if !legacy {
			continue
		}
		ok, err := s.tableExists(ctx, tx, marker)
		if err != nil {
			return err
		}
		if ok {
			if _, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)", migrationVersion(f), now); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (s *Store) appliedMigrations(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT version FROM schema_migrations")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out[v] = true
	}
	return out, rows.Err()
}

func (s *Store) applyMigration(ctx context.Context, version, body string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, body); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)", version, fmtTS(time.Now())); err != nil {
		return err
	}
	return tx.Commit()
}
