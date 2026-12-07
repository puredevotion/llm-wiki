package turso

import (
	"context"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
)

func TestTaskHAListRoundTrip(t *testing.T) {
	s := setupAgentDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	tk := &domain.Task{ID: "ha1", Title: "bins", Status: domain.TaskNext, HAList: "todo.house_tasks", CreatedAt: now, UpdatedAt: now}
	if err := s.Tasks().Save(ctx, tk); err != nil {
		t.Fatal(err)
	}
	got, err := s.Tasks().FindByID(ctx, "ha1")
	if err != nil || got == nil || got.HAList != "todo.house_tasks" {
		t.Fatalf("got %+v, %v", got, err)
	}
	tk.HAList = ""
	if err := s.Tasks().Save(ctx, tk); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Tasks().FindByID(ctx, "ha1"); got.HAList != "" {
		t.Errorf("ha_list not cleared: %q", got.HAList)
	}
}
