package services

import (
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
)

// Only the configured todo lists and calendars (WithEntities) are ever written. A flag that names
// any other entity is ignored, so a task or event cannot be used to write into an arbitrary Home
// Assistant list or calendar.

func TestTaskFlaggedForUnconfiguredListIsNotSynced(t *testing.T) {
	e := newSyncEnv(t)
	e.task(t, NewTask{Title: "Steal", HAList: "todo.someone_elses"})
	assertCounts(t, e.run(t), map[string]int{})
	if len(e.ha.todos["todo.someone_elses"]) != 0 || e.ha.callsMatching("todo.add") != 0 {
		t.Fatalf("wrote to an unconfigured list: %v %v", e.ha.todos, e.ha.calls)
	}
}

func TestEventFlaggedForUnconfiguredCalendarIsNotSynced(t *testing.T) {
	e := newSyncEnv(t)
	e.event(t, "evt1", "Steal", syncT0.Add(48*time.Hour), map[string]any{"ha_calendar": "calendar.someone_elses"})
	assertCounts(t, e.run(t), map[string]int{})
	if len(e.ha.cal["calendar.someone_elses"]) != 0 {
		t.Fatalf("wrote to an unconfigured calendar: %v", e.ha.cal)
	}
}

func TestMovingToUnconfiguredListUnlinksWithoutWriting(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Bins", HAList: list})
	e.run(t)
	e.taskNow = e.taskNow.Add(time.Minute)
	if _, err := e.tasks.Update(t.Context(), tk.ID, TaskPatch{HAList: ptr("todo.someone_elses")}); err != nil {
		t.Fatal(err)
	}
	assertCounts(t, e.run(t), map[string]int{"task.drop_mapping": 1})
	if len(e.ha.todos["todo.someone_elses"]) != 0 || len(e.ha.todos[list]) != 1 {
		t.Fatalf("HA: %v", e.ha.todos)
	}
}

func TestSyncsWithHA(t *testing.T) {
	for _, tc := range []struct {
		id   string
		meta map[string]any
		want bool
	}{
		{"evt1", nil, false},
		{"evt1", map[string]any{"ha_calendar": " "}, false},
		{"evt1", map[string]any{"ha_calendar": cal}, true},
		{haEventID(cal, "a"), nil, true},
	} {
		if got := SyncsWithHA(&domain.Event{ID: tc.id, Metadata: tc.meta}); got != tc.want {
			t.Errorf("%s %v: %v", tc.id, tc.meta, got)
		}
	}
	if SyncsWithHA(nil) {
		t.Error("nil")
	}
}
