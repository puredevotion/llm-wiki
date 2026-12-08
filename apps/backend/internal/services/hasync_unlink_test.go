package services

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/clients/homeassistant"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

func (e *syncEnv) taskCount(t *testing.T) int {
	t.Helper()
	all, err := e.st.Tasks().List(context.Background(), repositories.TaskFilter{})
	if err != nil {
		t.Fatal(err)
	}
	return len(all)
}

// Unflagging a task leaves its Home Assistant item alone and never imports it back as a second task.
func TestUnflaggedTaskIsNotReimported(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Bins", HAList: list})
	e.run(t)
	if _, err := e.tasks.Update(context.Background(), tk.ID, TaskPatch{HAList: ptr("")}); err != nil {
		t.Fatal(err)
	}
	assertCounts(t, e.run(t), map[string]int{"task.drop_mapping": 1})
	assertCounts(t, e.run(t), map[string]int{})
	assertCounts(t, e.run(t), map[string]int{})
	if n := e.taskCount(t); n != 1 {
		t.Fatalf("the unlinked HA item was imported again: %d tasks", n)
	}
	if len(e.ha.todos[list]) != 1 {
		t.Error("HA item must stay")
	}
}

// Moving a task to another list creates it there and leaves the old item alone, without a duplicate.
func TestMovedTaskIsNotReimported(t *testing.T) {
	e := newSyncEnv(t)
	e.svc.WithEntities([]string{list, "todo.other"}, []string{cal})
	tk := e.task(t, NewTask{Title: "Bins", HAList: list})
	e.run(t)
	if _, err := e.tasks.Update(context.Background(), tk.ID, TaskPatch{HAList: ptr("todo.other")}); err != nil {
		t.Fatal(err)
	}
	e.run(t)
	assertCounts(t, e.run(t), map[string]int{})
	if n := e.taskCount(t); n != 1 {
		t.Fatalf("duplicate after a move: %d tasks", n)
	}
	if len(e.ha.todos[list]) != 1 || len(e.ha.todos["todo.other"]) != 1 {
		t.Fatalf("HA: %+v", e.ha.todos)
	}
	if sn := e.snap(t, domain.HASyncTask, tk.ID); sn == nil || sn.HAEntity != "todo.other" {
		t.Fatalf("mapping: %+v", sn)
	}
}

// Flagging the task for its old list again links it back to the item it had there.
func TestReflaggedTaskRelinksItsOldItem(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Bins", Notes: "blue", HAList: list})
	e.run(t)
	_, _ = e.tasks.Update(context.Background(), tk.ID, TaskPatch{HAList: ptr("")})
	e.run(t)
	_, _ = e.tasks.Update(context.Background(), tk.ID, TaskPatch{HAList: ptr(list), Title: ptr("Bins out")})
	e.run(t)
	if e.ha.callsMatching("todo.add") != 1 || len(e.ha.todos[list]) != 1 {
		t.Fatalf("must relink, not add: %v", e.ha.calls)
	}
	if sn := e.snap(t, domain.HASyncTask, tk.ID); sn == nil || sn.HAUID != "u1" {
		t.Fatalf("mapping: %+v", sn)
	}
	if e.ha.todos[list][0].Summary != "Bins out" {
		t.Errorf("relinked item must get the kbase edit: %+v", e.ha.todos[list][0])
	}
	assertCounts(t, e.run(t), map[string]int{})
	if n := e.taskCount(t); n != 1 {
		t.Fatalf("tasks: %d", n)
	}
}

// An unlinked item that is later removed in Home Assistant is forgotten.
func TestUnlinkedItemIsForgottenWhenRemovedInHA(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Bins", HAList: list})
	e.run(t)
	_, _ = e.tasks.Update(context.Background(), tk.ID, TaskPatch{HAList: ptr("")})
	e.run(t)
	e.ha.removeTodo(list, "u1")
	e.run(t)
	if rows, _ := e.st.HASync().ListUnlinked(context.Background(), domain.HASyncTask); len(rows) != 0 {
		t.Errorf("unlinked rows: %+v", rows)
	}
}

func haTimed(uid, summary string, start time.Time, loc *time.Location) homeassistant.CalendarEvent {
	return homeassistant.CalendarEvent{UID: uid, Summary: summary,
		Start: homeassistant.CalendarTime{DateTime: start.In(loc).Format(time.RFC3339)},
		End:   homeassistant.CalendarTime{DateTime: start.Add(time.Hour).In(loc).Format(time.RFC3339)}}
}

// An event imported from Home Assistant that is re-recorded without the flag keeps the owner's
// edits: it is not imported again over them.
func TestImportedEventUnflagKeepsKBaseEdits(t *testing.T) {
	e := newSyncEnv(t)
	start := syncT0.Add(24 * time.Hour)
	e.ha.cal[cal] = []homeassistant.CalendarEvent{haTimed("a", "Plumber", start, e.ha.loc)}
	e.run(t)
	id := haEventID(cal, "a")
	ev := e.getEvent(t, id)
	ev.Body = "my private notes"
	ev.Metadata = map[string]any{"people": "bob"}
	if err := e.st.Timeline().Save(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	e.run(t)
	e.run(t)
	got := e.getEvent(t, id)
	if got.Body != "my private notes" || got.Metadata["people"] != "bob" || eventFlag(got) != "" {
		t.Fatalf("kbase edits overwritten: body=%q meta=%v", got.Body, got.Metadata)
	}
	if all, _ := e.st.Timeline().Fetch(context.Background(), nil, nil, 100); len(all) != 1 {
		t.Fatalf("events: %d", len(all))
	}
}

// A kbase-created event that is unflagged is not imported back as a second event.
func TestUnflaggedEventIsNotReimported(t *testing.T) {
	e := newSyncEnv(t)
	e.event(t, "evt1", "Bins", syncT0.Add(48*time.Hour), flagged())
	e.run(t)
	ev := e.getEvent(t, "evt1")
	ev.Metadata = map[string]any{}
	_ = e.st.Timeline().Save(context.Background(), ev)
	e.run(t)
	assertCounts(t, e.run(t), map[string]int{})
	if all, _ := e.st.Timeline().Fetch(context.Background(), nil, nil, 100); len(all) != 1 {
		t.Fatalf("duplicate event: %d", len(all))
	}
}

// An import never overwrites an existing kbase event that happens to have the import id.
func TestImportNeverOverwritesAnExistingEvent(t *testing.T) {
	e := newSyncEnv(t)
	start := syncT0.Add(24 * time.Hour)
	id := haEventID(cal, "b")
	e.event(t, id, "Mine", start, map[string]any{"people": "bob"})
	e.ha.cal[cal] = []homeassistant.CalendarEvent{haTimed("b", "Theirs", start, e.ha.loc)}
	e.run(t)
	e.run(t)
	got := e.getEvent(t, id)
	if got.Title != "Mine" || got.Metadata["people"] != "bob" || eventFlag(got) != "" {
		t.Fatalf("existing event overwritten: %+v", got)
	}
}

// Adopting an item by title never wipes kbase notes and never adopts a completed item for an open
// task.
func TestAdoptByTitleKeepsNotesAndSkipsCompletedItems(t *testing.T) {
	e := newSyncEnv(t)
	e.ha.todos[list] = []homeassistant.TodoItem{{UID: "old", Summary: "Take out bins", Status: homeassistant.TodoCompleted}}
	tk := e.task(t, NewTask{Title: "Take out bins", Notes: "blue bin, Thursday 7:00", Status: domain.TaskNext, HAList: list})
	e.run(t)
	got := e.getTask(t, tk.ID)
	if got.Notes != "blue bin, Thursday 7:00" || got.Status != domain.TaskNext {
		t.Fatalf("adoption changed the task: %+v", got)
	}
	if sn := e.snap(t, domain.HASyncTask, tk.ID); sn == nil || sn.HAUID == "old" {
		t.Fatalf("a completed item must not be adopted for an open task: %+v", sn)
	}
	assertCounts(t, e.run(t), map[string]int{})
}

// Adoption fills fields that are empty on one side and keeps kbase where both have a value.
func TestAdoptByTitleMergesEmptyFields(t *testing.T) {
	e := newSyncEnv(t)
	e.ha.todos[list] = []homeassistant.TodoItem{
		{UID: "x1", Summary: "walk lucy", Description: "leash", Status: homeassistant.TodoNeedsAction},
		{UID: "x2", Summary: "Bins", Status: homeassistant.TodoNeedsAction},
	}
	a := e.task(t, NewTask{Title: "Walk Lucy", HAList: list})
	b := e.task(t, NewTask{Title: "Bins", Notes: "blue bin", HAList: list})
	e.run(t)
	if got := e.getTask(t, a.ID); got.Notes != "leash" || got.Title != "Walk Lucy" {
		t.Errorf("kbase must take the HA description: %+v", got)
	}
	if got := e.getTask(t, b.ID); got.Notes != "blue bin" {
		t.Errorf("kbase notes must stay: %+v", got)
	}
	byUID := map[string]homeassistant.TodoItem{}
	for _, it := range e.ha.todos[list] {
		byUID[it.UID] = it
	}
	if byUID["x1"].Description != "leash" || byUID["x2"].Description != "blue bin" || len(byUID) != 2 {
		t.Errorf("HA after adoption: %+v", byUID)
	}
	assertCounts(t, e.run(t), map[string]int{})
}

// Adopting an HA event by title and start never blanks its description or location.
func TestEventAdoptionKeepsHAFields(t *testing.T) {
	e := newSyncEnv(t)
	start := syncT0.Add(48 * time.Hour)
	ev := haTimed("d", "Dentist", start, e.ha.loc)
	ev.Description, ev.Location = "bring card", "clinic"
	e.ha.cal[cal] = []homeassistant.CalendarEvent{ev}
	e.event(t, "evt1", "Dentist", start, flagged())
	e.run(t)
	if got := e.ha.cal[cal][0]; got.Description != "bring card" || got.Location != "clinic" {
		t.Fatalf("HA event blanked: %+v", got)
	}
	if got := e.getEvent(t, "evt1"); got.Body != "bring card" || metaString(got, "location") != "clinic" {
		t.Errorf("kbase must take the HA fields: %+v", got)
	}
	assertCounts(t, e.run(t), map[string]int{})
}

// When both sides changed, kbase wins for tasks and events alike, and the HA version is kept in
// the mapping note.
func TestConflictKBaseWinsAndKeepsTheLoser(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Plant", Notes: "n", HAList: list})
	e.run(t)
	e.taskNow = syncT0.Add(-time.Second)
	_, _ = e.tasks.Update(context.Background(), tk.ID, TaskPatch{Notes: ptr("water twice")})
	e.ha.setTodo(list, "u1", func(it *homeassistant.TodoItem) { it.Summary = "ha edit" })
	e.now = syncT0.Add(5 * time.Minute)
	e.run(t)
	if got := e.getTask(t, tk.ID); got.Notes != "water twice" || got.Title != "Plant" {
		t.Errorf("kbase must win: %+v", got)
	}
	if it := e.ha.todos[list][0]; it.Summary != "Plant" || it.Description != "water twice" {
		t.Errorf("HA after conflict: %+v", it)
	}
	if sn := e.snap(t, domain.HASyncTask, tk.ID); sn == nil || !strings.Contains(sn.Note, "ha edit") {
		t.Errorf("the HA version must be kept in the note: %+v", sn)
	}
	// Even when the kbase edit is older than the sync clock by a lot.
	e2 := newSyncEnv(t)
	e2.event(t, "evt1", "Bins", syncT0.Add(48*time.Hour), flagged())
	e2.run(t)
	ev := e2.getEvent(t, "evt1")
	ev.Body = "kb body"
	_ = e2.st.Timeline().Save(context.Background(), ev)
	e2.ha.cal[cal][0].Summary = "ha title"
	e2.run(t)
	if got := e2.getEvent(t, "evt1"); got.Title != "Bins" || got.Body != "kb body" {
		t.Errorf("kbase must win for events too: %+v", got)
	}
	if sn := e2.snap(t, domain.HASyncEvent, "evt1"); sn == nil || !strings.Contains(sn.Note, "ha title") {
		t.Errorf("the HA version must be kept in the note: %+v", sn)
	}
}

// Lists without description support (the Shopping List) never get a description and never wipe
// kbase notes.
func TestListWithoutDescriptionSupport(t *testing.T) {
	e := newSyncEnv(t)
	const shop = "todo.shopping_list"
	e.svc.WithEntities([]string{list, shop}, []string{cal})
	e.ha.noDesc = map[string]bool{shop: true}
	tk := e.task(t, NewTask{Title: "Milk", Notes: "oat", HAList: shop})
	assertCounts(t, e.run(t), map[string]int{"task.create_in_ha": 1})
	done := domain.TaskDone
	e.taskNow = syncT0.Add(-time.Minute)
	_, _ = e.tasks.Update(context.Background(), tk.ID, TaskPatch{Status: &done})
	assertCounts(t, e.run(t), map[string]int{"task.push_to_ha": 1})
	if it := e.ha.todos[shop][0]; it.Status != homeassistant.TodoCompleted {
		t.Fatalf("HA: %+v", it)
	}
	e.ha.setTodo(shop, "u1", func(it *homeassistant.TodoItem) { it.Summary = "Oat milk" })
	assertCounts(t, e.run(t), map[string]int{"task.pull_to_kb": 1})
	if got := e.getTask(t, tk.ID); got.Title != "Oat milk" || got.Notes != "oat" {
		t.Errorf("notes must survive: %+v", got)
	}
	// Editing only the notes does not touch HA.
	_, _ = e.tasks.Update(context.Background(), tk.ID, TaskPatch{Notes: ptr("barista")})
	assertCounts(t, e.run(t), map[string]int{})
}

// A done task whose completion failed to reach HA is pushed again, never reopened.
func TestCreateDoneFailureIsRetriedNotReopened(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Done", Status: domain.TaskDone, HAList: list})
	e.ha.failOp = "update"
	if rep, _ := e.svc.RunOnce(context.Background()); len(rep.Errors) == 0 {
		t.Fatal("the failed completion must be reported")
	}
	e.ha.failOp = ""
	assertCounts(t, e.run(t), map[string]int{"task.push_to_ha": 1})
	if got := e.getTask(t, tk.ID); got.Status != domain.TaskDone {
		t.Fatalf("task reopened: %+v", got)
	}
	if it := e.ha.todos[list][0]; it.Status != homeassistant.TodoCompleted {
		t.Fatalf("HA: %+v", it)
	}
}

type unlinkFailRepo struct{ repositories.HASyncRepository }

func (unlinkFailRepo) SaveUnlinked(context.Context, *domain.HASyncUnlinked) error {
	return errors.New("db down")
}
func (unlinkFailRepo) DeleteUnlinked(context.Context, string, string, string) error {
	return errors.New("db down")
}

// When the unlink cannot be stored the mapping stays and nothing is imported or created.
func TestUnlinkAndAdoptFailuresAreReported(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Bins", HAList: list})
	e.run(t)
	_, _ = e.tasks.Update(context.Background(), tk.ID, TaskPatch{HAList: ptr("")})
	e.svc.repo = unlinkFailRepo{e.st.HASync()}
	if rep, _ := e.svc.RunOnce(context.Background()); len(rep.Errors) == 0 {
		t.Fatal("unlink failure must be reported")
	}
	if e.snap(t, domain.HASyncTask, tk.ID) == nil || e.taskCount(t) != 1 {
		t.Fatal("the mapping must stay and nothing may be imported")
	}
	// Features unreadable: the list is skipped.
	e = newSyncEnv(t)
	e.task(t, NewTask{Title: "Bins", HAList: list})
	e.ha.failOp = "features"
	if rep, _ := e.svc.RunOnce(context.Background()); len(rep.Errors) == 0 || len(e.ha.todos[list]) != 0 {
		t.Fatalf("features failure: %+v", rep)
	}
	// Adoption that cannot write Home Assistant saves no mapping.
	e = newSyncEnv(t)
	e.ha.todos[list] = []homeassistant.TodoItem{{UID: "x1", Summary: "bins", Status: homeassistant.TodoNeedsAction}}
	tk = e.task(t, NewTask{Title: "Bins", HAList: list})
	e.ha.failOp = "update"
	if rep, _ := e.svc.RunOnce(context.Background()); len(rep.Errors) == 0 || e.snap(t, domain.HASyncTask, tk.ID) != nil {
		t.Fatalf("adopt failure: %+v", rep)
	}
	// Event adoption that cannot write kbase saves no mapping.
	e = newSyncEnv(t)
	start := syncT0.Add(48 * time.Hour)
	ev := haTimed("d", "Dentist", start, e.ha.loc)
	ev.Description = "bring card"
	e.ha.cal[cal] = []homeassistant.CalendarEvent{ev}
	e.event(t, "evt1", "Dentist", start, flagged())
	e.timeline.failOn = "record"
	if rep, _ := e.svc.RunOnce(context.Background()); len(rep.Errors) == 0 || e.snap(t, domain.HASyncEvent, "evt1") != nil {
		t.Fatalf("event adopt failure: %+v", rep)
	}
}

// Re-flagging an event whose old Home Assistant event is outside the listed window creates a new
// one, but keeps the unlink row: the old event is never imported as a duplicate once it comes back
// into the window.
func TestRelinkOutsideWindowKeepsTheUnlinkRow(t *testing.T) {
	e := newSyncEnv(t)
	e.event(t, "evt1", "Vet", syncT0.Add(48*time.Hour), flagged())
	e.run(t)
	ev := e.getEvent(t, "evt1")
	ev.Metadata = map[string]any{}
	_ = e.st.Timeline().Save(context.Background(), ev)
	e.run(t)
	far := syncT0.Add(400 * 24 * time.Hour)
	e.ha.cal[cal][0].Start = homeassistant.CalendarTime{DateTime: far.In(e.ha.loc).Format(time.RFC3339)}
	e.ha.cal[cal][0].End = homeassistant.CalendarTime{DateTime: far.Add(time.Hour).In(e.ha.loc).Format(time.RFC3339)}
	ev = e.getEvent(t, "evt1")
	ev.Metadata = flagged()
	_ = e.st.Timeline().Save(context.Background(), ev)
	e.run(t)
	if rows, _ := e.st.HASync().ListUnlinked(context.Background(), domain.HASyncEvent); len(rows) != 1 {
		t.Fatalf("unlink row of the unused old event must stay: %d", len(rows))
	}
	e.now = syncT0.Add(60 * 24 * time.Hour)
	e.run(t)
	if all, _ := e.st.Timeline().Fetch(context.Background(), nil, nil, 100); len(all) != 1 {
		t.Fatalf("old HA event imported as a duplicate: %d events", len(all))
	}
}

// Re-flagging an open task never reopens the old item the owner completed in Home Assistant while
// the task was unlinked: a fresh item is created and the completed one is left alone (and never
// imported).
func TestRelinkNeverReopensACompletedItem(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Bins", HAList: list})
	e.run(t)
	_, _ = e.tasks.Update(context.Background(), tk.ID, TaskPatch{HAList: ptr("")})
	e.run(t)
	e.ha.setTodo(list, "u1", func(it *homeassistant.TodoItem) { it.Status = homeassistant.TodoCompleted })
	_, _ = e.tasks.Update(context.Background(), tk.ID, TaskPatch{HAList: ptr(list)})
	e.run(t)
	for _, it := range e.ha.todos[list] {
		if it.UID == "u1" && it.Status != homeassistant.TodoCompleted {
			t.Fatalf("completed item reopened: %+v", it)
		}
	}
	if sn := e.snap(t, domain.HASyncTask, tk.ID); sn == nil || sn.HAUID == "u1" {
		t.Fatalf("mapping: %+v", sn)
	}
	assertCounts(t, e.run(t), map[string]int{})
	if n := e.taskCount(t); n != 1 {
		t.Fatalf("tasks: %d", n)
	}
}
