package turso

import (
	"context"
	"errors"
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
