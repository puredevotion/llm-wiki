package services

import (
	"context"
	"strings"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/clients/homeassistant"
	"llm-wiki/apps/backend/internal/domain"
)

// A chore ticked off in Home Assistant while an agent edited the task's notes keeps its completion:
// only the done state changed in Home Assistant, so that field comes from there and the rest from
// kbase.
func TestConflictKeepsHACompletionWhenKBaseChangedOtherFields(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Feed Lucy", Notes: "n", HAList: list})
	e.run(t)
	e.taskNow = syncT0.Add(-time.Second)
	_, _ = e.tasks.Update(context.Background(), tk.ID, TaskPatch{Notes: ptr("half a cup")})
	e.ha.setTodo(list, "u1", func(it *homeassistant.TodoItem) { it.Status = homeassistant.TodoCompleted })
	e.now = syncT0.Add(5 * time.Minute)
	e.run(t)
	if it := e.ha.todos[list][0]; it.Status != homeassistant.TodoCompleted || it.Description != "half a cup" {
		t.Errorf("HA after merge: %+v", it)
	}
	if got := e.getTask(t, tk.ID); got.Status != domain.TaskDone || got.Notes != "half a cup" {
		t.Errorf("kbase after merge: %+v", got)
	}
	e.now = syncT0.Add(10 * time.Minute)
	if rep := e.run(t); len(rep.Counts) != 0 {
		t.Errorf("merge must settle: %v", rep.Counts)
	}
}

// An event moved in Home Assistant while its body changed in kbase keeps the new time.
func TestConflictKeepsHATimeWhenKBaseChangedOtherFields(t *testing.T) {
	e := newSyncEnv(t)
	e.event(t, "evt1", "Vet", syncT0.Add(48*time.Hour), flagged())
	e.run(t)
	ev := e.getEvent(t, "evt1")
	ev.Body = "bring papers"
	_ = e.st.Timeline().Save(context.Background(), ev)
	moved := syncT0.Add(72 * time.Hour)
	e.ha.cal[cal][0].Start = homeassistant.CalendarTime{DateTime: moved.In(e.ha.loc).Format(time.RFC3339)}
	e.ha.cal[cal][0].End = homeassistant.CalendarTime{DateTime: moved.Add(time.Hour).In(e.ha.loc).Format(time.RFC3339)}
	e.now = syncT0.Add(5 * time.Minute)
	e.run(t)
	start, _, err := e.ha.cal[cal][0].Times(e.ha.loc)
	if err != nil || !start.Equal(moved) || e.ha.cal[cal][0].Description != "bring papers" {
		t.Errorf("HA after merge: %+v", e.ha.cal[cal][0])
	}
	if got := e.getEvent(t, "evt1"); got.StartsAt == nil || !got.StartsAt.Equal(moved) || got.Body != "bring papers" {
		t.Errorf("kbase after merge: %+v", got)
	}
	e.now = syncT0.Add(10 * time.Minute)
	if rep := e.run(t); len(rep.Counts) != 0 {
		t.Errorf("merge must settle: %v", rep.Counts)
	}
}

// When the fields cannot be told apart, kbase still wins, and the note keeps the Home Assistant
// status, time and location as well as its text.
func TestConflictNoteRecordsStatusAndTime(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Plant", Notes: "n", HAList: list})
	e.run(t)
	e.taskNow = syncT0.Add(-time.Second)
	_, _ = e.tasks.Update(context.Background(), tk.ID, TaskPatch{Notes: ptr("water twice")})
	e.ha.setTodo(list, "u1", func(it *homeassistant.TodoItem) {
		it.Summary, it.Status = "ha edit", homeassistant.TodoCompleted
	})
	e.now = syncT0.Add(5 * time.Minute)
	e.run(t)
	if sn := e.snap(t, domain.HASyncTask, tk.ID); sn == nil || !strings.Contains(sn.Note, "ha edit") || !strings.Contains(sn.Note, "completed") {
		t.Errorf("note must keep the HA status: %+v", sn)
	}

	e2 := newSyncEnv(t)
	e2.event(t, "evt1", "Bins", syncT0.Add(48*time.Hour), flagged())
	e2.run(t)
	ev := e2.getEvent(t, "evt1")
	ev.Body = "kb body"
	_ = e2.st.Timeline().Save(context.Background(), ev)
	moved := syncT0.Add(72 * time.Hour)
	e2.ha.cal[cal][0].Summary, e2.ha.cal[cal][0].Location = "ha title", "street"
	e2.ha.cal[cal][0].Start = homeassistant.CalendarTime{DateTime: moved.In(e2.ha.loc).Format(time.RFC3339)}
	e2.ha.cal[cal][0].End = homeassistant.CalendarTime{DateTime: moved.Add(time.Hour).In(e2.ha.loc).Format(time.RFC3339)}
	e2.run(t)
	sn := e2.snap(t, domain.HASyncEvent, "evt1")
	if sn == nil || !strings.Contains(sn.Note, "ha title") || !strings.Contains(sn.Note, "street") || !strings.Contains(sn.Note, moved.Format(time.RFC3339)) {
		t.Errorf("note must keep the HA time and location: %+v", sn)
	}
}
