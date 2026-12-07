package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/clients/homeassistant"
	"llm-wiki/apps/backend/internal/domain"
)

// The normal Home Assistant list flow: tick an item off, then clear completed items.

// The sync saw the completion before the item was cleared: the kbase task is already done, so the
// item is finished, not deleted. Nothing is marked and nothing is recreated.
func TestTodoClearedAfterCompletionSyncedIsFinished(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Milk", HAList: list})
	e.run(t)
	e.ha.setTodo(list, "u1", func(it *homeassistant.TodoItem) { it.Status = homeassistant.TodoCompleted })
	assertCounts(t, e.run(t), map[string]int{"task.pull_to_kb": 1})
	e.ha.removeTodo(list, "u1")
	assertCounts(t, e.run(t), map[string]int{"task.drop_mapping": 1})
	got := e.getTask(t, tk.ID)
	if got.Status != domain.TaskDone || got.HAList != "" {
		t.Fatalf("task: %+v", got)
	}
	if e.snap(t, domain.HASyncTask, tk.ID) != nil {
		t.Error("mapping must be dropped")
	}
	assertCounts(t, e.run(t), map[string]int{})
	if len(e.ha.todos[list]) != 0 || e.ha.callsMatching("todo.add") != 1 {
		t.Fatalf("item came back: %+v", e.ha.todos[list])
	}
	if m, _ := e.svc.Marked(context.Background()); len(m) != 0 {
		t.Errorf("marked: %+v", m)
	}
}

// Completed and cleared between two runs: the sync cannot tell this from a deletion, so the item
// is marked (with its title). Resolving it as completed finishes the task without recreating it.
func TestTodoCompletedAndClearedBetweenRunsCanBeResolvedAsDone(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Milk", HAList: list})
	e.run(t)
	e.ha.setTodo(list, "u1", func(it *homeassistant.TodoItem) { it.Status = homeassistant.TodoCompleted })
	e.ha.removeTodo(list, "u1")
	assertCounts(t, e.run(t), map[string]int{"task.mark_ha_deleted": 1})
	marked, err := e.svc.Marked(context.Background())
	if err != nil || len(marked) != 1 || marked[0].Title != "Milk" {
		t.Fatalf("marked: %+v %v", marked, err)
	}
	if err := e.svc.Resolve(context.Background(), domain.HASyncTask, tk.ID, ResolveComplete); err != nil {
		t.Fatal(err)
	}
	got := e.getTask(t, tk.ID)
	if got.Status != domain.TaskDone || got.HAList != "" {
		t.Fatalf("task: %+v", got)
	}
	assertCounts(t, e.run(t), map[string]int{})
	if len(e.ha.todos[list]) != 0 {
		t.Fatalf("item came back: %+v", e.ha.todos[list])
	}
}

// A marked item whose task the owner completes in kbase is finished on the next run.
func TestMarkedTodoFinishedWhenTaskCompletedInKB(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Milk", HAList: list})
	e.run(t)
	e.ha.removeTodo(list, "u1")
	assertCounts(t, e.run(t), map[string]int{"task.mark_ha_deleted": 1})
	e.taskNow = e.taskNow.Add(time.Minute)
	if _, err := e.tasks.Update(context.Background(), tk.ID, TaskPatch{Status: ptr(domain.TaskDone)}); err != nil {
		t.Fatal(err)
	}
	assertCounts(t, e.run(t), map[string]int{"task.drop_mapping": 1})
	assertCounts(t, e.run(t), map[string]int{})
	if len(e.ha.todos[list]) != 0 || e.getTask(t, tk.ID).HAList != "" {
		t.Fatalf("HA %+v task %+v", e.ha.todos[list], e.getTask(t, tk.ID))
	}
}

// Keep only in kbase: the task stops syncing and is not recreated.
func TestResolveUnlinkKeepsTaskOnlyInKB(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Bins", HAList: list})
	e.run(t)
	e.ha.removeTodo(list, "u1")
	e.run(t)
	if err := e.svc.Resolve(context.Background(), domain.HASyncTask, tk.ID, ResolveUnlink); err != nil {
		t.Fatal(err)
	}
	got := e.getTask(t, tk.ID)
	if got.HAList != "" || got.Status == domain.TaskDone {
		t.Fatalf("task: %+v", got)
	}
	assertCounts(t, e.run(t), map[string]int{})
	if len(e.ha.todos[list]) != 0 {
		t.Fatal("recreated")
	}
}

// Deleted in kbase, kept in Home Assistant: unlinking leaves the HA item alone and never imports it.
func TestResolveUnlinkOfKBDeletedTaskDoesNotReimport(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Bins", HAList: list})
	e.run(t)
	e.hidden.hidden[tk.ID] = true
	assertCounts(t, e.run(t), map[string]int{"task.mark_kb_deleted": 1})
	if err := e.svc.Resolve(context.Background(), domain.HASyncTask, tk.ID, ResolveUnlink); err != nil {
		t.Fatal(err)
	}
	assertCounts(t, e.run(t), map[string]int{})
	if len(e.ha.todos[list]) != 1 || e.taskCount(t) != 1 {
		t.Fatalf("HA %+v tasks %d", e.ha.todos[list], e.taskCount(t))
	}
}

// Keep only in kbase for an event: the flag is removed and the event is not recreated.
func TestResolveUnlinkEvent(t *testing.T) {
	e := newSyncEnv(t)
	e.event(t, "evt1", "Bins", syncT0.Add(48*time.Hour), flagged())
	e.run(t)
	e.ha.cal[cal] = nil
	assertCounts(t, e.run(t), map[string]int{"event.mark_ha_deleted": 1})
	if m, _ := e.svc.Marked(context.Background()); len(m) != 1 || m[0].Title != "Bins" {
		t.Fatalf("marked: %+v", m)
	}
	if err := e.svc.Resolve(context.Background(), domain.HASyncEvent, "evt1", ResolveUnlink); err != nil {
		t.Fatal(err)
	}
	if ev := e.getEvent(t, "evt1"); eventFlag(ev) != "" || ev.Title != "Bins" {
		t.Fatalf("event: %+v", ev)
	}
	assertCounts(t, e.run(t), map[string]int{})
	if len(e.ha.cal[cal]) != 0 {
		t.Fatal("recreated")
	}
}

func TestResolveRejectsUnknownHowAndCompleteForEvents(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Bins", HAList: list})
	e.event(t, "evt1", "Bins", syncT0.Add(48*time.Hour), flagged())
	e.run(t)
	e.ha.removeTodo(list, "u1")
	e.ha.cal[cal] = nil
	e.run(t)
	if err := e.svc.Resolve(context.Background(), domain.HASyncTask, tk.ID, "explode"); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("unknown how: %v", err)
	}
	if err := e.svc.Resolve(context.Background(), domain.HASyncEvent, "evt1", ResolveComplete); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("complete event: %v", err)
	}
	if m, _ := e.svc.Marked(context.Background()); len(m) != 2 {
		t.Errorf("failed resolves must keep the marks: %+v", m)
	}
	// Completing needs the kbase task: not for an item deleted in kbase.
	e2 := newSyncEnv(t)
	tk2 := e2.task(t, NewTask{Title: "Bins", HAList: list})
	e2.run(t)
	e2.hidden.hidden[tk2.ID] = true
	e2.run(t)
	if err := e2.svc.Resolve(context.Background(), domain.HASyncTask, tk2.ID, ResolveComplete); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("complete a task kbase no longer has: %v", err)
	}
}
