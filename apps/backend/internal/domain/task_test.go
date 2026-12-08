package domain

import (
	"encoding/json"
	"testing"
	"time"
)

func TestStatusValidation(t *testing.T) {
	for _, s := range TaskStatuses() {
		if !s.Valid() {
			t.Errorf("%s must be valid", s)
		}
	}
	want := []TaskStatus{TaskInbox, TaskNext, TaskInProgress, TaskWaiting, TaskSomeday, TaskDone}
	if got := TaskStatuses(); len(got) != len(want) {
		t.Fatalf("board order: %v", got)
	} else {
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("board order: %v, want %v", got, want)
			}
		}
	}
	if TaskInProgress != "in_progress" {
		t.Errorf("stored value: %q", TaskInProgress)
	}
	for _, s := range []TaskStatus{"", "bogus", "Inbox"} {
		if s.Valid() {
			t.Errorf("%q must be invalid", s)
		}
	}
	for _, s := range []ProjectStatus{ProjectActive, ProjectPaused, ProjectDone} {
		if !s.Valid() {
			t.Errorf("%s must be valid", s)
		}
	}
	if ProjectStatus("").Valid() || ProjectStatus("archived").Valid() {
		t.Error("unknown project status accepted")
	}
}

// The JSON shape is the public REST contract.
func TestTaskJSONContract(t *testing.T) {
	due := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	b, _ := json.Marshal(Task{ID: "t", Title: "x", Status: TaskNext, ProjectID: "p", DueAt: &due, Position: 1.5})
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	for _, k := range []string{"id", "title", "notes", "status", "project_id", "due_at", "position", "created_at", "updated_at"} {
		if _, ok := m[k]; !ok {
			t.Errorf("missing %q in %s", k, b)
		}
	}
	for _, k := range []string{"assignee_actor_id", "waiting_on_actor_id", "context", "scheduled_at", "completed_at"} {
		if _, ok := m[k]; ok {
			t.Errorf("unset %q must be omitted in %s", k, b)
		}
	}
	if m["due_at"] != "2026-12-07T09:00:00Z" {
		t.Errorf("due_at must be RFC3339: %v", m["due_at"])
	}
}
