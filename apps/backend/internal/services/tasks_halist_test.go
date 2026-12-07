package services

import (
	"context"
	"errors"
	"testing"

	"llm-wiki/apps/backend/internal/domain"
)

func TestTaskHAListCreateAndPatch(t *testing.T) {
	e := newTaskEnv(t)
	ctx := context.Background()
	task := e.task(t, NewTask{Title: "bins", HAList: " todo.house_tasks "})
	if task.HAList != "todo.house_tasks" {
		t.Fatalf("got %q", task.HAList)
	}
	task, err := e.tasks.Update(ctx, task.ID, TaskPatch{HAList: ptr("")})
	if err != nil || task.HAList != "" {
		t.Fatalf("%+v %v", task, err)
	}
	if _, err = e.tasks.Update(ctx, task.ID, TaskPatch{HAList: ptr("not an entity")}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("want invalid input, got %v", err)
	}
	if _, err = e.tasks.Create(ctx, NewTask{Title: "x", HAList: "light.kitchen"}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("non-todo entity must be rejected, got %v", err)
	}
}
