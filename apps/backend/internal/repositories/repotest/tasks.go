package repotest

import (
	"context"
	"errors"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

func ProjectContract(t *testing.T, repo repositories.ProjectRepository) {
	ctx := context.Background()
	if p, err := repo.FindByID(ctx, "missing"); err != nil || p != nil {
		t.Fatalf("missing project: %v %v", p, err)
	}
	p1 := &domain.Project{ID: "p1", Name: "Alpha", Status: domain.ProjectActive, Description: "first",
		Metadata: map[string]any{"k": "v"}, CreatedAt: base, UpdatedAt: base}
	p2 := &domain.Project{ID: "p2", Name: "Beta", Status: domain.ProjectPaused, CreatedAt: base.Add(time.Minute), UpdatedAt: base.Add(time.Minute)}
	for _, p := range []*domain.Project{p1, p2} {
		if err := repo.Save(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	got, err := repo.FindByID(ctx, "p1")
	if err != nil || got == nil || got.Name != "Alpha" || got.Status != domain.ProjectActive || got.Description != "first" ||
		got.Metadata["k"] != "v" || !got.CreatedAt.Equal(base) || !got.UpdatedAt.Equal(base) {
		t.Fatalf("roundtrip: %+v %v", got, err)
	}
	if got, _ := repo.FindByID(ctx, "p2"); got.Metadata == nil {
		t.Fatal("metadata must never be nil")
	}
	// Save upserts.
	p1.Name, p1.Status, p1.UpdatedAt = "Alpha 2", domain.ProjectDone, base.Add(time.Hour)
	if err := repo.Save(ctx, p1); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.FindByID(ctx, "p1")
	if got.Name != "Alpha 2" || got.Status != domain.ProjectDone || !got.CreatedAt.Equal(base) || !got.UpdatedAt.Equal(base.Add(time.Hour)) {
		t.Fatalf("upsert: %+v", got)
	}
	all, err := repo.List(ctx, "", 0)
	if err != nil || len(all) != 2 || all[0].ID != "p2" {
		t.Fatalf("list newest first: %+v %v", all, err)
	}
	if lim, _ := repo.List(ctx, "", 1); len(lim) != 1 {
		t.Fatal("limit")
	}
	if done, _ := repo.List(ctx, domain.ProjectDone, 0); len(done) != 1 || done[0].ID != "p1" {
		t.Fatalf("status filter: %+v", done)
	}
}

// TaskContract exercises a task repository. actorIDs are two actors that
// exist in the backing store (adapters that enforce actor references need
// them); the projects repository shares the store with tasks.
func TaskContract(t *testing.T, projects repositories.ProjectRepository, tasks repositories.TaskRepository, actorIDs [2]string) {
	ctx := context.Background()
	for _, id := range []string{"pa", "pb"} {
		if err := projects.Save(ctx, &domain.Project{ID: id, Name: id, Status: domain.ProjectActive, CreatedAt: base, UpdatedAt: base}); err != nil {
			t.Fatal(err)
		}
	}
	if tk, err := tasks.FindByID(ctx, "missing"); err != nil || tk != nil {
		t.Fatalf("missing task: %v %v", tk, err)
	}
	due := base.Add(24 * time.Hour)
	sched := base.Add(2 * time.Hour)
	done := base.Add(3 * time.Hour)
	full := &domain.Task{ID: "t1", Title: "Write spec", Notes: "n", Status: domain.TaskNext, ProjectID: "pa",
		AssigneeActorID: actorIDs[0], WaitingOnActorID: actorIDs[1], Context: "@desk", DueAt: &due, ScheduledAt: &sched,
		CompletedAt: &done, Position: 2.5, CreatedAt: base, UpdatedAt: base.Add(time.Minute)}
	if err := tasks.Save(ctx, full); err != nil {
		t.Fatal(err)
	}
	got, err := tasks.FindByID(ctx, "t1")
	if err != nil || got == nil {
		t.Fatalf("find: %v %v", got, err)
	}
	if got.Title != "Write spec" || got.Notes != "n" || got.Status != domain.TaskNext || got.ProjectID != "pa" ||
		got.AssigneeActorID != actorIDs[0] || got.WaitingOnActorID != actorIDs[1] || got.Context != "@desk" ||
		got.DueAt == nil || !got.DueAt.Equal(due) || got.ScheduledAt == nil || !got.ScheduledAt.Equal(sched) ||
		got.CompletedAt == nil || !got.CompletedAt.Equal(done) || got.Position != 2.5 ||
		!got.CreatedAt.Equal(base) || !got.UpdatedAt.Equal(base.Add(time.Minute)) {
		t.Fatalf("roundtrip: %+v", got)
	}

	// Empty optional refs and times stay empty (stored as NULL).
	bare := &domain.Task{ID: "t2", Title: "Bare", Status: domain.TaskInbox, Position: 0, CreatedAt: base.Add(time.Second), UpdatedAt: base}
	if err := tasks.Save(ctx, bare); err != nil {
		t.Fatalf("empty refs must be stored as NULL: %v", err)
	}
	got, _ = tasks.FindByID(ctx, "t2")
	if got.ProjectID != "" || got.AssigneeActorID != "" || got.WaitingOnActorID != "" || got.DueAt != nil || got.ScheduledAt != nil || got.CompletedAt != nil {
		t.Fatalf("bare: %+v", got)
	}

	// Unknown project is a reference error and nothing is stored.
	bad := &domain.Task{ID: "t-bad", Title: "x", Status: domain.TaskInbox, ProjectID: "nope", CreatedAt: base, UpdatedAt: base}
	if err := tasks.Save(ctx, bad); !errors.Is(err, domain.ErrInvalidReference) {
		t.Fatalf("unknown project: %v", err)
	}
	if tk, _ := tasks.FindByID(ctx, "t-bad"); tk != nil {
		t.Fatal("rejected task must not be stored")
	}

	// Upsert keeps created_at semantics of the caller and replaces fields.
	full.Title, full.Status, full.DueAt, full.CompletedAt, full.WaitingOnActorID = "Write spec v2", domain.TaskDone, nil, nil, ""
	if err := tasks.Save(ctx, full); err != nil {
		t.Fatal(err)
	}
	got, _ = tasks.FindByID(ctx, "t1")
	if got.Title != "Write spec v2" || got.Status != domain.TaskDone || got.DueAt != nil || got.CompletedAt != nil || got.WaitingOnActorID != "" {
		t.Fatalf("upsert: %+v", got)
	}

	// More tasks for ordering and filters.
	mk := func(id string, st domain.TaskStatus, pos float64, project, assignee string, due *time.Time) {
		t.Helper()
		if err := tasks.Save(ctx, &domain.Task{ID: id, Title: id, Status: st, Position: pos, ProjectID: project,
			AssigneeActorID: assignee, DueAt: due, CreatedAt: base.Add(time.Hour), UpdatedAt: base}); err != nil {
			t.Fatal(err)
		}
	}
	d1, d2, d3 := base.Add(48*time.Hour), base.Add(72*time.Hour), base.Add(96*time.Hour)
	mk("n3", domain.TaskNext, 3, "pa", "", &d1)
	mk("n1", domain.TaskNext, 1, "pb", actorIDs[0], &d2)
	mk("n2", domain.TaskNext, 2, "", actorIDs[1], &d3)

	ids := func(f repositories.TaskFilter) []string {
		t.Helper()
		list, err := tasks.List(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, tk := range list {
			out = append(out, tk.ID)
		}
		return out
	}
	eq := func(name string, got []string, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: got %v want %v", name, got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("%s: got %v want %v", name, got, want)
			}
		}
	}
	eq("column order", ids(repositories.TaskFilter{Status: domain.TaskNext}), "n1", "n2", "n3")
	eq("project", ids(repositories.TaskFilter{ProjectID: "pa"}), "t1", "n3")
	eq("assignee", ids(repositories.TaskFilter{AssigneeActorID: actorIDs[1]}), "n2")
	eq("limit", ids(repositories.TaskFilter{Status: domain.TaskNext, Limit: 2}), "n1", "n2")
	eq("exclude done", ids(repositories.TaskFilter{ProjectID: "pa", ExcludeDone: true}), "n3")
	before := base.Add(72 * time.Hour)
	eq("due before", ids(repositories.TaskFilter{DueBefore: &before}), "n3")
	from := base.Add(72 * time.Hour)
	eq("due from", ids(repositories.TaskFilter{DueFrom: &from, Status: domain.TaskNext}), "n1", "n2")
	eq("due range", ids(repositories.TaskFilter{DueFrom: &from, DueBefore: &d3}), "n1")

	if n, err := tasks.Count(ctx, repositories.TaskFilter{Status: domain.TaskNext}); err != nil || n != 3 {
		t.Fatalf("count: %d %v", n, err)
	}
	if n, _ := tasks.Count(ctx, repositories.TaskFilter{ExcludeDone: true, DueBefore: &d3}); n != 2 {
		t.Fatalf("count overdue-ish: %d", n)
	}
	if n, _ := tasks.Count(ctx, repositories.TaskFilter{Status: domain.TaskDone}); n != 1 {
		t.Fatalf("count done: %d", n)
	}
}
