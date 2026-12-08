package services

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/clients/homeassistant"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
	"llm-wiki/apps/backend/internal/storage/memory"
)

// ---- fakes ---------------------------------------------------------------

type fakeHA struct {
	mu       sync.Mutex
	todos    map[string][]homeassistant.TodoItem
	cal      map[string][]homeassistant.CalendarEvent
	loc      *time.Location
	seq      int
	failList map[string]bool // entity -> list/events call fails
	failOp   string          // "add", "update", "create_event", "update_event", "location", "features"
	calls    []string
	noDesc   map[string]bool // todo entities without description support (reject a description)
	// entered and gate, when set, make TodoItems signal that a run is in progress and wait.
	entered chan struct{}
	gate    chan struct{}
}

func newFakeHA() *fakeHA {
	loc, _ := time.LoadLocation("Europe/Amsterdam")
	return &fakeHA{todos: map[string][]homeassistant.TodoItem{}, cal: map[string][]homeassistant.CalendarEvent{}, loc: loc, failList: map[string]bool{}}
}

func (f *fakeHA) log(s string) { f.calls = append(f.calls, s) }

func (f *fakeHA) callsMatching(prefix string) int {
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func (f *fakeHA) TodoItems(_ context.Context, entity string) ([]homeassistant.TodoItem, error) {
	if f.gate != nil {
		f.entered <- struct{}{}
		<-f.gate
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failList[entity] {
		return nil, errors.New("boom")
	}
	return append([]homeassistant.TodoItem(nil), f.todos[entity]...), nil
}

func (f *fakeHA) AddTodoItem(_ context.Context, entity, summary, description string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log("todo.add " + summary)
	if f.failOp == "add" {
		return "", errors.New("add failed")
	}
	if f.noDesc[entity] && description != "" {
		return "", errors.New("status 400: update_field_not_supported")
	}
	f.seq++
	uid := fmt.Sprintf("u%d", f.seq)
	f.todos[entity] = append(f.todos[entity], homeassistant.TodoItem{UID: uid, Summary: summary, Description: description, Status: homeassistant.TodoNeedsAction})
	return uid, nil
}

func (f *fakeHA) UpdateTodoItem(_ context.Context, entity, uid string, u homeassistant.TodoUpdate) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log("todo.update " + uid)
	if f.failOp == "update" {
		return errors.New("update failed")
	}
	if f.noDesc[entity] && u.Description != nil {
		return errors.New("status 400: update_field_not_supported")
	}
	for i := range f.todos[entity] {
		it := &f.todos[entity][i]
		if it.UID == uid {
			if u.Summary != nil {
				it.Summary = *u.Summary
			}
			if u.Description != nil {
				it.Description = *u.Description
			}
			if u.Status != "" {
				it.Status = u.Status
			}
		}
	}
	return nil
}

func (f *fakeHA) TodoSupportsDescription(_ context.Context, entity string) (bool, error) {
	if f.failOp == "features" {
		return false, errors.New("no state")
	}
	return !f.noDesc[entity], nil
}

func (f *fakeHA) removeTodo(entity, uid string) {
	var keep []homeassistant.TodoItem
	for _, it := range f.todos[entity] {
		if it.UID != uid {
			keep = append(keep, it)
		}
	}
	f.todos[entity] = keep
}

func (f *fakeHA) setTodo(entity, uid string, fn func(*homeassistant.TodoItem)) {
	for i := range f.todos[entity] {
		if f.todos[entity][i].UID == uid {
			fn(&f.todos[entity][i])
		}
	}
}

func (f *fakeHA) HALocation(context.Context) (*time.Location, error) {
	if f.failOp == "location" {
		return nil, errors.New("no tz")
	}
	return f.loc, nil
}

func (f *fakeHA) CalendarEvents(_ context.Context, entity string, start, end time.Time) ([]homeassistant.CalendarEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failList[entity] {
		return nil, errors.New("boom")
	}
	var out []homeassistant.CalendarEvent
	for _, ev := range f.cal[entity] {
		s, _, err := ev.Times(f.loc)
		if err == nil && (s.Before(start) || !s.Before(end)) {
			continue
		}
		out = append(out, ev)
	}
	return out, nil
}

func (f *fakeHA) toCal(uid string, ev homeassistant.NewCalendarEvent) homeassistant.CalendarEvent {
	out := homeassistant.CalendarEvent{UID: uid, Summary: ev.Summary, Description: ev.Description, Location: ev.Location}
	if ev.AllDay {
		// As the real client: dates in HA's zone, the end at least the day after the start.
		sd, ed := homeassistant.AllDayDates(ev.Start, ev.End, f.loc)
		out.Start = homeassistant.CalendarTime{Date: sd}
		out.End = homeassistant.CalendarTime{Date: ed}
	} else {
		out.Start = homeassistant.CalendarTime{DateTime: ev.Start.In(f.loc).Format(time.RFC3339)}
		out.End = homeassistant.CalendarTime{DateTime: ev.End.In(f.loc).Format(time.RFC3339)}
	}
	return out
}

func (f *fakeHA) CreateCalendarEvent(_ context.Context, entity string, ev homeassistant.NewCalendarEvent) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log("cal.create " + ev.Summary)
	if f.failOp == "create_event" {
		return "", errors.New("create failed")
	}
	f.seq++
	uid := fmt.Sprintf("c%d", f.seq)
	f.cal[entity] = append(f.cal[entity], f.toCal(uid, ev))
	return uid, nil
}

func (f *fakeHA) UpdateCalendarEvent(_ context.Context, entity, uid string, ev homeassistant.NewCalendarEvent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log("cal.update " + uid)
	if f.failOp == "update_event" {
		return errors.New("update failed")
	}
	for i := range f.cal[entity] {
		if f.cal[entity][i].UID == uid {
			f.cal[entity][i] = f.toCal(uid, ev)
		}
	}
	return nil
}

type fakeCreds struct {
	err    error
	called int
}

func (f *fakeCreds) Credentials(_ context.Context, kind string) (map[string]string, map[string]string, error) {
	f.called++
	if kind != "homeassistant" {
		return nil, nil, ErrUnknownConnector
	}
	if f.err != nil {
		return nil, nil, f.err
	}
	return map[string]string{"url": "http://ha.local:8123"}, map[string]string{"token": "s3cr3t-token"}, nil
}

// hidingTasks lets a test make tasks vanish, as if deleted, which the repository interface cannot do.
type hidingTasks struct {
	repositories.TaskRepository
	hidden map[string]bool
}

func (h hidingTasks) List(ctx context.Context, f repositories.TaskFilter) ([]*domain.Task, error) {
	all, err := h.TaskRepository.List(ctx, f)
	var out []*domain.Task
	for _, t := range all {
		if !h.hidden[t.ID] {
			out = append(out, t)
		}
	}
	return out, err
}

type timelineAdapter struct {
	repo   repositories.TimelineRepository
	hidden map[string]bool
	failOn string // "record", "fetch", "get"
}

func (a *timelineAdapter) RecordEvent(ctx context.Context, e *domain.Event) error {
	if a.failOn == "record" {
		return errors.New("record failed")
	}
	return a.repo.Save(ctx, e)
}

func (a *timelineAdapter) GetEvent(ctx context.Context, id string) (*domain.Event, error) {
	if a.failOn == "get" {
		return nil, errors.New("get failed")
	}
	if a.hidden[id] {
		return nil, nil
	}
	return a.repo.FindByID(ctx, id)
}

func (a *timelineAdapter) FetchTimeline(ctx context.Context, s, e *time.Time, limit int) ([]*domain.Event, error) {
	if a.failOn == "fetch" {
		return nil, errors.New("fetch failed")
	}
	all, err := a.repo.Fetch(ctx, s, e, limit)
	var out []*domain.Event
	for _, ev := range all {
		if !a.hidden[ev.ID] {
			out = append(out, ev)
		}
	}
	return out, err
}

type syncEnv struct {
	st       *memory.Store
	ha       *fakeHA
	creds    *fakeCreds
	tasks    *TaskService
	hidden   *hidingTasks
	timeline *timelineAdapter
	svc      *HASyncService
	now      time.Time // clock of the sync service
	taskNow  time.Time // clock of the task service
}

var syncT0 = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

func newSyncEnv(t *testing.T) *syncEnv {
	t.Helper()
	e := &syncEnv{st: memory.NewStore(), ha: newFakeHA(), creds: &fakeCreds{}, now: syncT0, taskNow: syncT0.Add(-time.Hour)}
	e.tasks = NewTaskService(e.st.Tasks(), nil, withClock(func() time.Time { return e.taskNow }))
	e.hidden = &hidingTasks{TaskRepository: e.st.Tasks(), hidden: map[string]bool{}}
	e.timeline = &timelineAdapter{repo: e.st.Timeline(), hidden: map[string]bool{}}
	e.svc = NewHASyncService(e.creds, e.hidden, e.tasks, e.timeline, e.st.HASync())
	e.svc.newClient = func(url, token string) (HAClient, error) {
		if url != "http://ha.local:8123" || token != "s3cr3t-token" {
			t.Errorf("client built with %q %q", url, token)
		}
		return e.ha, nil
	}
	e.svc.WithEntities([]string{list}, []string{cal})
	e.svc.now = func() time.Time { return e.now }
	e.svc.logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	return e
}

func (e *syncEnv) run(t *testing.T) *HASyncReport {
	t.Helper()
	rep, err := e.svc.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Errors) > 0 {
		t.Fatalf("sync errors: %v", rep.Errors)
	}
	return rep
}

func (e *syncEnv) task(t *testing.T, in NewTask) *domain.Task {
	t.Helper()
	tk, err := e.tasks.Create(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func (e *syncEnv) getTask(t *testing.T, id string) *domain.Task {
	t.Helper()
	tk, err := e.tasks.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func (e *syncEnv) snap(t *testing.T, kind, kbID string) *domain.HASyncItem {
	t.Helper()
	rows, _ := e.st.HASync().List(context.Background(), kind)
	for _, r := range rows {
		if r.KBID == kbID {
			return r
		}
	}
	return nil
}

func assertCounts(t *testing.T, rep *HASyncReport, want map[string]int) {
	t.Helper()
	got := map[string]int{}
	for k, v := range rep.Counts {
		if v != 0 {
			got[k] = v
		}
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("counts: got %v want %v", got, want)
	}
}

const (
	list = "todo.house_tasks"
	cal  = "calendar.house_duties"
)

// ---- tasks ---------------------------------------------------------------

func TestTaskCreatedInKBGoesToHA(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Walk Lucy", Notes: "morning", HAList: list})
	e.task(t, NewTask{Title: "Not flagged"})
	rep := e.run(t)
	assertCounts(t, rep, map[string]int{"task.create_in_ha": 1})
	if got := e.ha.todos[list]; len(got) != 1 || got[0].Summary != "Walk Lucy" || got[0].Description != "morning" {
		t.Fatalf("HA: %+v", got)
	}
	if sn := e.snap(t, domain.HASyncTask, tk.ID); sn == nil || sn.HAUID != "u1" || sn.State != domain.HASyncSynced || sn.KBHash == "" {
		t.Errorf("snapshot: %+v", sn)
	}
	assertCounts(t, e.run(t), map[string]int{}) // idempotent
}

func TestDoneTaskCreatedAsCompletedInHA(t *testing.T) {
	e := newSyncEnv(t)
	e.task(t, NewTask{Title: "Done thing", Status: domain.TaskDone, HAList: list})
	e.run(t)
	if got := e.ha.todos[list]; len(got) != 1 || got[0].Status != homeassistant.TodoCompleted {
		t.Fatalf("HA: %+v", got)
	}
}

func TestTaskCreatedInHAComesToKB(t *testing.T) {
	e := newSyncEnv(t)
	e.ha.todos[list] = []homeassistant.TodoItem{
		{UID: "x1", Summary: "Buy dog food", Description: "Lucy", Status: homeassistant.TodoNeedsAction},
		{UID: "x2", Summary: "Old", Status: homeassistant.TodoCompleted},
		{UID: "x3", Summary: "  "}, // ignored
	}
	assertCounts(t, e.run(t), map[string]int{"task.create_in_kb": 2})
	all, _ := e.tasks.List(context.Background(), TaskQuery{})
	if len(all) != 2 {
		t.Fatalf("tasks: %+v", all)
	}
	byTitle := map[string]*domain.Task{}
	for _, tk := range all {
		byTitle[tk.Title] = tk
	}
	if tk := byTitle["Buy dog food"]; tk == nil || tk.HAList != list || tk.Notes != "Lucy" || tk.Status != domain.TaskInbox {
		t.Errorf("imported: %+v", tk)
	}
	if tk := byTitle["Old"]; tk == nil || tk.Status != domain.TaskDone {
		t.Errorf("completed item must become done: %+v", tk)
	}
	assertCounts(t, e.run(t), map[string]int{})
	if len(e.ha.todos[list]) != 3 {
		t.Error("nothing may be added back to HA")
	}
}

func TestEditsPropagateBothWays(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Bins", HAList: list})
	e.run(t)

	// kbase edit -> HA
	e.taskNow = syncT0.Add(-30 * time.Minute)
	if _, err := e.tasks.Update(context.Background(), tk.ID, TaskPatch{Title: ptr("Bins out"), Notes: ptr("front")}); err != nil {
		t.Fatal(err)
	}
	assertCounts(t, e.run(t), map[string]int{"task.push_to_ha": 1})
	if it := e.ha.todos[list][0]; it.Summary != "Bins out" || it.Description != "front" {
		t.Errorf("HA after push: %+v", it)
	}

	// HA edit -> kbase
	e.ha.setTodo(list, "u1", func(it *homeassistant.TodoItem) { it.Summary = "Bins in"; it.Description = "back" })
	assertCounts(t, e.run(t), map[string]int{"task.pull_to_kb": 1})
	if got := e.getTask(t, tk.ID); got.Title != "Bins in" || got.Notes != "back" {
		t.Errorf("kbase after pull: %+v", got)
	}
	assertCounts(t, e.run(t), map[string]int{})
}

func TestCompletedSyncsBothWays(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Dishes", Status: domain.TaskNext, HAList: list})
	e.run(t)

	// complete in HA -> done in kbase
	e.ha.setTodo(list, "u1", func(it *homeassistant.TodoItem) { it.Status = homeassistant.TodoCompleted })
	e.run(t)
	if got := e.getTask(t, tk.ID); got.Status != domain.TaskDone || got.CompletedAt == nil {
		t.Fatalf("not completed in kbase: %+v", got)
	}
	// reopen in HA -> next in kbase
	e.ha.setTodo(list, "u1", func(it *homeassistant.TodoItem) { it.Status = homeassistant.TodoNeedsAction })
	e.run(t)
	if got := e.getTask(t, tk.ID); got.Status != domain.TaskNext {
		t.Fatalf("not reopened in kbase: %+v", got)
	}
	// complete in kbase -> completed in HA
	e.taskNow = syncT0.Add(-10 * time.Minute)
	done := domain.TaskDone
	if _, err := e.tasks.Update(context.Background(), tk.ID, TaskPatch{Status: &done}); err != nil {
		t.Fatal(err)
	}
	e.run(t)
	if it := e.ha.todos[list][0]; it.Status != homeassistant.TodoCompleted {
		t.Fatalf("not completed in HA: %+v", it)
	}
	// moving between open columns does not touch HA
	open := domain.TaskNext
	if _, err := e.tasks.Update(context.Background(), tk.ID, TaskPatch{Status: &open}); err != nil {
		t.Fatal(err)
	}
	e.run(t)
	before := len(e.ha.calls)
	someday := domain.TaskSomeday
	if _, err := e.tasks.Update(context.Background(), tk.ID, TaskPatch{Status: &someday}); err != nil {
		t.Fatal(err)
	}
	e.run(t)
	if len(e.ha.calls) != before {
		t.Errorf("a move between open statuses must not call HA: %v", e.ha.calls[before:])
	}
}

// In progress is an open status: it syncs as needs_action, moving into or out of it never calls
// HA, and an HA-side edit does not reset it to next.
func TestInProgressStaysOpenAndIsNotResetByHA(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Dishes", Status: domain.TaskNext, HAList: list})
	e.run(t)
	e.taskNow = syncT0.Add(-10 * time.Minute)
	ip := domain.TaskInProgress
	if _, err := e.tasks.Update(context.Background(), tk.ID, TaskPatch{Status: &ip}); err != nil {
		t.Fatal(err)
	}
	before := len(e.ha.calls)
	e.run(t)
	if len(e.ha.calls) != before {
		t.Errorf("moving to in progress must not call HA: %v", e.ha.calls[before:])
	}
	if it := e.ha.todos[list][0]; it.Status != homeassistant.TodoNeedsAction {
		t.Fatalf("HA status: %+v", it)
	}
	e.ha.setTodo(list, "u1", func(it *homeassistant.TodoItem) { it.Description = "from HA" })
	e.run(t)
	if got := e.getTask(t, tk.ID); got.Status != domain.TaskInProgress {
		t.Fatalf("an HA edit reset the status: %+v", got)
	}
	e.ha.setTodo(list, "u1", func(it *homeassistant.TodoItem) { it.Status = homeassistant.TodoCompleted })
	e.run(t)
	if got := e.getTask(t, tk.ID); got.Status != domain.TaskDone {
		t.Fatalf("completing in HA must finish an in-progress task: %+v", got)
	}
}

func TestConflictKBaseWinsWhateverTheClocks(t *testing.T) {
	// Whether the kbase edit is older or newer than the moment the sync observes HA, kbase wins:
	// Home Assistant has no modified time, so there is no later change to pick.
	for _, at := range []time.Duration{-time.Minute, time.Minute} {
		e := newSyncEnv(t)
		tk := e.task(t, NewTask{Title: "Plant", HAList: list})
		e.run(t)
		e.taskNow = syncT0.Add(at)
		_, _ = e.tasks.Update(context.Background(), tk.ID, TaskPatch{Title: ptr("kb edit")})
		e.ha.setTodo(list, "u1", func(it *homeassistant.TodoItem) { it.Summary = "ha edit" })
		e.run(t)
		if it := e.ha.todos[list][0]; it.Summary != "kb edit" || e.getTask(t, tk.ID).Title != "kb edit" {
			t.Errorf("%v: kbase should win, HA has %q", at, it.Summary)
		}
	}
}

func TestAdoptIdenticalTitleInsteadOfDuplicating(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Walk Lucy", HAList: list})
	e.ha.todos[list] = []homeassistant.TodoItem{{UID: "x1", Summary: "walk lucy", Status: homeassistant.TodoNeedsAction}}
	rep := e.run(t)
	if len(e.ha.todos[list]) != 1 || e.ha.callsMatching("todo.add") != 0 {
		t.Fatalf("must adopt, not add: %+v", e.ha.todos[list])
	}
	if sn := e.snap(t, domain.HASyncTask, tk.ID); sn == nil || sn.HAUID != "x1" {
		t.Errorf("snapshot: %+v", sn)
	}
	// Titles differ only by case, so the content hashes differ: adopt, keeping the kbase title.
	assertCounts(t, rep, map[string]int{"task.adopt": 1})
	if e.ha.todos[list][0].Summary != "Walk Lucy" || e.getTask(t, tk.ID).Title != "Walk Lucy" {
		t.Errorf("adopted: %+v", e.ha.todos[list][0])
	}
	assertCounts(t, e.run(t), map[string]int{})
}

func TestDeletedInHAIsMarkedNotPropagated(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Bins", HAList: list})
	e.run(t)
	e.ha.removeTodo(list, "u1")
	assertCounts(t, e.run(t), map[string]int{"task.mark_ha_deleted": 1})
	if got := e.getTask(t, tk.ID); got.Title != "Bins" {
		t.Error("the kbase task must survive")
	}
	sn := e.snap(t, domain.HASyncTask, tk.ID)
	if sn.State != domain.HASyncHADeleted || sn.Note == "" {
		t.Errorf("snapshot: %+v", sn)
	}
	// stays marked, does not re-add, edits do not resurrect
	_, _ = e.tasks.Update(context.Background(), tk.ID, TaskPatch{Title: ptr("Bins!")})
	assertCounts(t, e.run(t), map[string]int{})
	if len(e.ha.todos[list]) != 0 || e.ha.callsMatching("todo.add") != 1 {
		t.Errorf("HA must stay empty: %+v", e.ha.todos[list])
	}
	marked, err := e.svc.Marked(context.Background())
	if err != nil || len(marked) != 1 || marked[0].KBID != tk.ID {
		t.Fatalf("Marked: %+v %v", marked, err)
	}
	// Resolve forgets the mark; the next run recreates it in HA.
	if err := e.svc.Resolve(context.Background(), domain.HASyncTask, tk.ID, ""); err != nil {
		t.Fatal(err)
	}
	assertCounts(t, e.run(t), map[string]int{"task.create_in_ha": 1})
	if marked, _ = e.svc.Marked(context.Background()); len(marked) != 0 {
		t.Errorf("still marked: %+v", marked)
	}
}

func TestDeletedInKBIsMarkedNotPropagated(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Bins", HAList: list})
	e.run(t)
	e.hidden.hidden[tk.ID] = true
	assertCounts(t, e.run(t), map[string]int{"task.mark_kb_deleted": 1})
	if len(e.ha.todos[list]) != 1 {
		t.Fatal("the HA item must survive")
	}
	assertCounts(t, e.run(t), map[string]int{}) // sticky, not re-imported as a new task
	if all, _ := e.st.Tasks().List(context.Background(), repositories.TaskFilter{}); len(all) != 1 {
		t.Errorf("must not re-import: %d tasks", len(all))
	}
	// Once the owner removes the HA item too, the mapping goes away.
	e.ha.removeTodo(list, "u1")
	assertCounts(t, e.run(t), map[string]int{"task.drop_mapping": 1})
	if e.snap(t, domain.HASyncTask, tk.ID) != nil {
		t.Error("mapping must be dropped")
	}
}

func TestResolveErrors(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Bins", HAList: list})
	e.run(t)
	if err := e.svc.Resolve(context.Background(), domain.HASyncTask, tk.ID, ""); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("a synced item cannot be resolved: %v", err)
	}
	if err := e.svc.Resolve(context.Background(), domain.HASyncTask, "nope", ""); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown item: %v", err)
	}
}

func TestUnflaggedTaskStopsSyncingAndHAKeepsItem(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Bins", HAList: list})
	e.run(t)
	_, _ = e.tasks.Update(context.Background(), tk.ID, TaskPatch{HAList: ptr("")})
	assertCounts(t, e.run(t), map[string]int{"task.drop_mapping": 1})
	if len(e.ha.todos[list]) != 1 {
		t.Error("HA item must stay")
	}
	// The orphaned HA item is remembered as unlinked, never re-imported as a second task.
	e.run(t)
	if all, _ := e.st.Tasks().List(context.Background(), repositories.TaskFilter{}); len(all) != 1 {
		t.Errorf("tasks: %d", len(all))
	}
}

func TestListFailureChangesNothing(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Bins", HAList: list})
	e.run(t)
	e.ha.failList[list] = true
	rep, err := e.svc.RunOnce(context.Background())
	if err != nil || len(rep.Errors) != 1 {
		t.Fatalf("report: %+v %v", rep, err)
	}
	if strings.Contains(strings.Join(rep.Errors, " "), "s3cr3t") {
		t.Error("errors must not contain secrets")
	}
	if sn := e.snap(t, domain.HASyncTask, tk.ID); sn.State != domain.HASyncSynced {
		t.Errorf("an unreadable list must not mark deletions: %+v", sn)
	}
}

func TestTaskWriteFailuresAreReported(t *testing.T) {
	e := newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Bins", HAList: list})
	e.ha.failOp = "add"
	rep, _ := e.svc.RunOnce(context.Background())
	if len(rep.Errors) != 1 || e.snap(t, domain.HASyncTask, tk.ID) != nil {
		t.Fatalf("add failure: %+v", rep)
	}
	e.ha.failOp = ""
	e.run(t)
	// push failure keeps the old snapshot so the next run retries
	e.taskNow = syncT0.Add(time.Minute)
	_, _ = e.tasks.Update(context.Background(), tk.ID, TaskPatch{Title: ptr("Bins2")})
	e.ha.failOp = "update"
	if rep, _ = e.svc.RunOnce(context.Background()); len(rep.Errors) != 1 {
		t.Fatalf("update failure: %+v", rep)
	}
	e.ha.failOp = ""
	assertCounts(t, e.run(t), map[string]int{"task.push_to_ha": 1})
	// completing a done task on create can fail separately
	e2 := newSyncEnv(t)
	e2.task(t, NewTask{Title: "D", Status: domain.TaskDone, HAList: list})
	e2.ha.failOp = "update"
	if rep, _ = e2.svc.RunOnce(context.Background()); len(rep.Errors) != 1 {
		t.Fatalf("complete failure: %+v", rep)
	}
	// pull that kbase rejects (HA title longer than allowed)
	e3 := newSyncEnv(t)
	tk3 := e3.task(t, NewTask{Title: "T", HAList: list})
	e3.run(t)
	e3.ha.setTodo(list, "u1", func(it *homeassistant.TodoItem) { it.Summary = strings.Repeat("x", maxTitleLen+1) })
	if rep, _ = e3.svc.RunOnce(context.Background()); len(rep.Errors) != 1 {
		t.Fatalf("pull failure: %+v", rep)
	}
	_ = tk3
	// import that kbase rejects
	e4 := newSyncEnv(t)
	e4.ha.todos[list] = []homeassistant.TodoItem{{UID: "z", Summary: strings.Repeat("x", maxTitleLen+1)}}
	if rep, _ = e4.svc.RunOnce(context.Background()); len(rep.Errors) != 1 {
		t.Fatalf("import failure: %+v", rep)
	}
}

func TestRunOnceConfigAndClientErrors(t *testing.T) {
	e := newSyncEnv(t)
	e.creds.err = ErrNotConfigured
	rep, err := e.svc.RunOnce(context.Background())
	if err != nil || !rep.Skipped {
		t.Fatalf("not configured must skip: %+v %v", rep, err)
	}
	e.creds.err = errors.New("db down")
	if _, err = e.svc.RunOnce(context.Background()); err == nil {
		t.Error("credential errors must surface")
	}
	e.creds.err = nil
	e.svc.newClient = func(string, string) (HAClient, error) { return nil, errors.New("bad url") }
	if _, err = e.svc.RunOnce(context.Background()); err == nil {
		t.Error("client errors must surface")
	}
	// the default factory builds a real client without dialing
	e2 := NewHASyncService(e.creds, e.st.Tasks(), e.tasks, nil, e.st.HASync())
	if c, err := e2.newClient("http://127.0.0.1:1", "tok"); err != nil || c == nil {
		t.Errorf("default factory: %v %v", c, err)
	}
	if _, err := e2.newClient("not a url", "tok"); err == nil {
		t.Error("default factory must validate")
	}
}

func TestRunLoopRunsAndStops(t *testing.T) {
	e := newSyncEnv(t)
	e.task(t, NewTask{Title: "Bins", HAList: list})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.svc.Run(ctx, time.Millisecond); close(done) }()
	deadline := time.After(5 * time.Second)
	for {
		e.ha.mu.Lock()
		n := len(e.ha.todos[list])
		e.ha.mu.Unlock()
		if n == 1 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("loop never synced")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("loop did not stop")
	}
	// disabled interval returns at once
	e.svc.Run(context.Background(), 0)
}

func TestTickLogsWithoutPanicking(t *testing.T) {
	e := newSyncEnv(t)
	e.creds.err = ErrNotConfigured
	e.svc.tick(context.Background()) // skipped
	e.creds.err = errors.New("db down")
	e.svc.tick(context.Background()) // error
	e.creds.err = nil
	e.ha.failList[list] = true
	e.task(t, NewTask{Title: "Bins", HAList: list})
	e.svc.tick(context.Background()) // item errors
	e.ha.failList[list] = false
	e.svc.tick(context.Background()) // counts
}

func TestStoreFailuresDoNotPanic(t *testing.T) {
	e := newSyncEnv(t)
	e.svc.repo = failingSyncRepo{}
	e.task(t, NewTask{Title: "Bins", HAList: list})
	rep, err := e.svc.RunOnce(context.Background())
	if err != nil || len(rep.Errors) == 0 {
		t.Fatalf("%+v %v", rep, err)
	}
	if _, err := e.svc.Marked(context.Background()); err == nil {
		t.Error("Marked must surface store errors")
	}
	if err := e.svc.Resolve(context.Background(), domain.HASyncTask, "x", ""); err == nil {
		t.Error("Resolve must surface store errors")
	}
}

type failingSyncRepo struct{}

func (failingSyncRepo) List(context.Context, string) ([]*domain.HASyncItem, error) {
	return nil, errors.New("db down")
}
func (failingSyncRepo) Save(context.Context, *domain.HASyncItem) error { return errors.New("db down") }
func (failingSyncRepo) Delete(context.Context, string, string) error   { return errors.New("db down") }
func (failingSyncRepo) ListUnlinked(context.Context, string) ([]*domain.HASyncUnlinked, error) {
	return nil, errors.New("db down")
}
func (failingSyncRepo) SaveUnlinked(context.Context, *domain.HASyncUnlinked) error {
	return errors.New("db down")
}
func (failingSyncRepo) DeleteUnlinked(context.Context, string, string, string) error {
	return errors.New("db down")
}

// saveFailRepo reads and deletes but cannot save, to cover the save-error paths.
type saveFailRepo struct{ repositories.HASyncRepository }

func (saveFailRepo) Save(context.Context, *domain.HASyncItem) error { return errors.New("db down") }

type deleteFailRepo struct{ repositories.HASyncRepository }

func (deleteFailRepo) Delete(context.Context, string, string) error { return errors.New("db down") }

func TestSnapshotWriteFailuresAreReported(t *testing.T) {
	e := newSyncEnv(t)
	e.task(t, NewTask{Title: "Bins", HAList: list})
	e.svc.repo = saveFailRepo{e.st.HASync()}
	rep, _ := e.svc.RunOnce(context.Background())
	if len(rep.Errors) == 0 {
		t.Error("create: save failure must be reported")
	}
	// imports and marks and drops
	e = newSyncEnv(t)
	e.ha.todos[list] = []homeassistant.TodoItem{{UID: "z", Summary: "A"}}
	e.run(t)
	e.svc.repo = saveFailRepo{e.st.HASync()}
	e.ha.removeTodo(list, "z")
	if rep, _ = e.svc.RunOnce(context.Background()); len(rep.Errors) == 0 {
		t.Error("mark: save failure must be reported")
	}
	e = newSyncEnv(t)
	e.ha.todos[list] = []homeassistant.TodoItem{{UID: "z", Summary: "A"}}
	e.svc.repo = saveFailRepo{e.st.HASync()}
	if rep, _ = e.svc.RunOnce(context.Background()); len(rep.Errors) == 0 {
		t.Error("import: save failure must be reported")
	}
	// drop and unlink
	e = newSyncEnv(t)
	tk := e.task(t, NewTask{Title: "Bins", HAList: list})
	e.run(t)
	e.svc.repo = deleteFailRepo{e.st.HASync()}
	_, _ = e.tasks.Update(context.Background(), tk.ID, TaskPatch{HAList: ptr("")})
	if rep, _ = e.svc.RunOnce(context.Background()); len(rep.Errors) == 0 {
		t.Error("unlink: delete failure must be reported")
	}
	e.hidden.hidden[tk.ID] = true
	e.ha.removeTodo(list, "u1")
	e.svc.repo = e.st.HASync()
	e.run(t) // mapping already gone
	e = newSyncEnv(t)
	tk = e.task(t, NewTask{Title: "Bins", HAList: list})
	e.run(t)
	e.hidden.hidden[tk.ID] = true
	e.ha.removeTodo(list, "u1")
	e.svc.repo = deleteFailRepo{e.st.HASync()}
	if rep, _ = e.svc.RunOnce(context.Background()); len(rep.Errors) == 0 {
		t.Error("drop: delete failure must be reported")
	}
}
