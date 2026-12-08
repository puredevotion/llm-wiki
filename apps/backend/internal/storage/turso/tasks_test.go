package turso

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
	"llm-wiki/apps/backend/internal/repositories/repotest"
)

func seedActors(t *testing.T, s *Store) [2]string {
	t.Helper()
	ids := [2]string{"act1", "act2"}
	for _, id := range ids {
		if err := s.Actors().Save(context.Background(), &domain.Actor{ID: id, Kind: "person", DisplayName: id, CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	return ids
}

func TestProjectContract(t *testing.T) { repotest.ProjectContract(t, setupAgentDB(t).Projects()) }

func TestTaskContract(t *testing.T) {
	s := setupAgentDB(t)
	repotest.TaskContract(t, s.Projects(), s.Tasks(), seedActors(t, s))
}

func TestTaskRejectsUnknownActor(t *testing.T) {
	s := setupAgentDB(t)
	ctx := context.Background()
	now := time.Now()
	for _, tk := range []*domain.Task{
		{ID: "x1", Title: "x", Status: domain.TaskInbox, AssigneeActorID: "ghost", CreatedAt: now, UpdatedAt: now},
		{ID: "x2", Title: "x", Status: domain.TaskWaiting, WaitingOnActorID: "ghost", CreatedAt: now, UpdatedAt: now},
	} {
		if err := s.Tasks().Save(ctx, tk); !errors.Is(err, domain.ErrInvalidReference) {
			t.Errorf("%s: %v", tk.ID, err)
		}
	}
}

func TestTaskSchemaEnforcesEnums(t *testing.T) {
	s := setupAgentDB(t)
	ctx := context.Background()
	if _, err := s.db.ExecContext(ctx, "INSERT INTO tasks (id, title, status, created_at, updated_at) VALUES ('b', 't', 'bogus', 'x', 'x')"); err == nil {
		t.Error("task status must be constrained")
	}
	if _, err := s.db.ExecContext(ctx, "INSERT INTO projects (id, name, status, created_at, updated_at) VALUES ('b', 't', 'bogus', 'x', 'x')"); err == nil {
		t.Error("project status must be constrained")
	}
	if _, err := s.db.ExecContext(ctx, "INSERT INTO tasks (id, title, status, created_at, updated_at) VALUES ('ip', 't', 'in_progress', 'x', 'x')"); err != nil {
		t.Errorf("in_progress must be accepted: %v", err)
	}
}

// Migration 000014 rebuilds tasks to allow in_progress. Existing rows, the ha_list column and the
// indexes must survive it.
func TestInProgressMigrationKeepsTasks(t *testing.T) {
	s := newEmptyStore(t)
	ctx := context.Background()
	for _, f := range []string{"000001_initial.sql", "000002_agent_safety.sql", "000003_agent_kind.sql", "000004_approval_args_hash.sql", "000005_audit_decided_by.sql", "000006_domain_events.sql", "000007_projects_tasks.sql", "000008_fts_porter.sql", "000009_companies_news.sql", "000010_connectors.sql", "000011_ha_sync.sql", "000012_ha_sync_unlinked.sql", "000013_event_actors.sql"} {
		b, err := os.ReadFile(filepath.Join("../../../migrations", f))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Migrate(ctx, string(b)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	if _, err := s.db.ExecContext(ctx, "INSERT INTO tasks (id, title, notes, status, ha_list, position, due_at, created_at, updated_at) VALUES ('old', 'Old', 'n', 'waiting', 'todo.house_tasks', 2.5, '2026-12-08T10:00:00Z', 'c', 'u')"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("../../../migrations/000014_task_in_progress.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(ctx, string(b)); err != nil {
		t.Fatal(err)
	}
	var title, notes, status, haList, due string
	var pos float64
	if err := s.db.QueryRowContext(ctx, "SELECT title, notes, status, ha_list, position, due_at FROM tasks WHERE id = 'old'").Scan(&title, &notes, &status, &haList, &pos, &due); err != nil {
		t.Fatal(err)
	}
	if title != "Old" || notes != "n" || status != "waiting" || haList != "todo.house_tasks" || pos != 2.5 || due != "2026-12-08T10:00:00Z" {
		t.Errorf("row changed: %s %s %s %s %v %s", title, notes, status, haList, pos, due)
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE tasks SET status = 'in_progress' WHERE id = 'old'"); err != nil {
		t.Errorf("in_progress after migration: %v", err)
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE tasks SET status = 'bogus' WHERE id = 'old'"); err == nil {
		t.Error("status must stay constrained")
	}
	for _, idx := range []string{"idx_tasks_status_position", "idx_tasks_project", "idx_tasks_assignee", "idx_tasks_due"} {
		var n int
		if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?", idx).Scan(&n); err != nil || n != 1 {
			t.Errorf("index %s: %d %v", idx, n, err)
		}
	}
}

func TestTaskStoreErrorsSurface(t *testing.T) {
	s := setupAgentDB(t)
	ctx := context.Background()
	s.db.Close()
	f := repositories.TaskFilter{}
	if err := s.Tasks().Save(ctx, &domain.Task{ID: "a", Title: "a", Status: domain.TaskInbox}); err == nil {
		t.Error("save on closed db")
	}
	if err := s.Tasks().Save(ctx, &domain.Task{ID: "a", Title: "a", Status: domain.TaskInbox, ProjectID: "p"}); err == nil {
		t.Error("save with project on closed db")
	}
	if _, err := s.Tasks().FindByID(ctx, "a"); err == nil {
		t.Error("find on closed db")
	}
	if _, err := s.Tasks().List(ctx, f); err == nil {
		t.Error("list on closed db")
	}
	if _, err := s.Tasks().Count(ctx, f); err == nil {
		t.Error("count on closed db")
	}
	if err := s.Projects().Save(ctx, &domain.Project{ID: "a", Name: "a", Status: domain.ProjectActive}); err == nil {
		t.Error("project save on closed db")
	}
	if _, err := s.Projects().FindByID(ctx, "a"); err == nil {
		t.Error("project find on closed db")
	}
	if _, err := s.Projects().List(ctx, "", 0); err == nil {
		t.Error("project list on closed db")
	}
}
