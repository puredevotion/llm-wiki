package services

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
	"llm-wiki/apps/backend/internal/storage/memory"
)

var taskNow = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

// recGraph records graph writes; it fails on demand.
type recGraph struct {
	nodes map[string]string
	props map[string]map[string]any
	edges []string
	fail  bool
}

func (g *recGraph) UpsertNode(_ context.Context, id, label string, props map[string]any) error {
	if g.fail {
		return fmt.Errorf("graph down")
	}
	if g.nodes == nil {
		g.nodes = map[string]string{}
	}
	g.nodes[id] = label
	if g.props == nil {
		g.props = map[string]map[string]any{}
	}
	g.props[id] = props
	return nil
}

func (g *recGraph) CreateRelationship(_ context.Context, from, fromLabel, to, toLabel, rel string) error {
	if g.fail {
		return fmt.Errorf("graph down")
	}
	g.edges = append(g.edges, fmt.Sprintf("%s:%s-%s->%s:%s", fromLabel, from, rel, toLabel, to))
	return nil
}

func (g *recGraph) FetchGraph(context.Context) (*domain.GraphData, error) { return nil, nil }

type recPublisher struct{ got []ChangeEvent }

func (p *recPublisher) PublishChange(_ context.Context, e ChangeEvent) { p.got = append(p.got, e) }

type taskEnv struct {
	st       *memory.Store
	graph    *recGraph
	pub      *recPublisher
	projects *ProjectService
	tasks    *TaskService
	seq      int
}

func newTaskEnv(t *testing.T) *taskEnv {
	t.Helper()
	e := &taskEnv{st: memory.NewStore(), graph: &recGraph{}, pub: &recPublisher{}}
	clock := func() time.Time { return taskNow }
	e.projects = NewProjectService(e.st.Projects(), e.graph, WithChangePublisher(e.pub), withClock(clock))
	e.tasks = NewTaskService(e.st.Tasks(), e.graph, WithChangePublisher(e.pub), withClock(clock))
	return e
}

func ptr[T any](v T) *T { return &v }

func (e *taskEnv) task(t *testing.T, in NewTask) *domain.Task {
	t.Helper()
	tk, err := e.tasks.Create(context.Background(), in)
	if err != nil {
		t.Fatalf("create %+v: %v", in, err)
	}
	return tk
}

func order(t *testing.T, e *taskEnv, st domain.TaskStatus) string {
	t.Helper()
	list, err := e.tasks.List(context.Background(), TaskQuery{Status: st})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i, tk := range list {
		if tk.Position != float64(i) {
			t.Errorf("column %s positions must be 0..n-1: %s has %v at index %d", st, tk.Title, tk.Position, i)
		}
		ids = append(ids, tk.Title)
	}
	return strings.Join(ids, ",")
}

func TestProjectServiceCreateValidatesAndDefaults(t *testing.T) {
	e := newTaskEnv(t)
	ctx := context.Background()
	for _, in := range []NewProject{{}, {Name: "   "}, {Name: "x", Status: "bogus"}} {
		if _, err := e.projects.Create(ctx, in); !errors.Is(err, domain.ErrInvalidInput) {
			t.Errorf("%+v: want ErrInvalidInput, got %v", in, err)
		}
	}
	p, err := e.projects.Create(ctx, NewProject{Name: " Launch "})
	if err != nil {
		t.Fatal(err)
	}
	if p.ID == "" || p.Name != "Launch" || p.Status != domain.ProjectActive || p.Metadata == nil || !p.CreatedAt.Equal(taskNow) || !p.UpdatedAt.Equal(taskNow) {
		t.Fatalf("defaults: %+v", p)
	}
	if e.graph.nodes[p.ID] != "Project" {
		t.Fatalf("project node not upserted: %+v", e.graph.nodes)
	}
	if len(e.pub.got) != 1 || e.pub.got[0].Kind != "project" || e.pub.got[0].Op != "created" || e.pub.got[0].ID != p.ID {
		t.Fatalf("change hook: %+v", e.pub.got)
	}
}

func TestProjectServiceUpdateGetList(t *testing.T) {
	e := newTaskEnv(t)
	ctx := context.Background()
	p, _ := e.projects.Create(ctx, NewProject{Name: "A", Description: "d", Metadata: map[string]any{"k": 1}})
	if _, err := e.projects.Update(ctx, p.ID, ProjectPatch{Name: ptr(" ")}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("empty name: %v", err)
	}
	if _, err := e.projects.Update(ctx, p.ID, ProjectPatch{Status: ptr(domain.ProjectStatus("x"))}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("bad status: %v", err)
	}
	if _, err := e.projects.Update(ctx, "missing", ProjectPatch{Name: ptr("x")}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
	got, err := e.projects.Update(ctx, p.ID, ProjectPatch{Name: ptr("B"), Status: ptr(domain.ProjectPaused), Description: ptr("new"), Metadata: map[string]any{"z": true}})
	if err != nil || got.Name != "B" || got.Status != domain.ProjectPaused || got.Description != "new" || got.Metadata["z"] != true {
		t.Fatalf("update: %+v %v", got, err)
	}
	// An empty patch changes nothing but is still valid.
	same, err := e.projects.Update(ctx, p.ID, ProjectPatch{})
	if err != nil || same.Name != "B" {
		t.Fatalf("empty patch: %+v %v", same, err)
	}
	if g, err := e.projects.Get(ctx, p.ID); err != nil || g.Name != "B" {
		t.Fatalf("get: %+v %v", g, err)
	}
	if _, err := e.projects.Get(ctx, "missing"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("get missing: %v", err)
	}
	e.projects.Create(ctx, NewProject{Name: "C"})
	if all, _ := e.projects.List(ctx, "", 0); len(all) != 2 {
		t.Errorf("list: %d", len(all))
	}
	if paused, _ := e.projects.List(ctx, domain.ProjectPaused, 0); len(paused) != 1 {
		t.Errorf("filter: %d", len(paused))
	}
	if _, err := e.projects.List(ctx, "bogus", 0); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("bad filter: %v", err)
	}
	if e.pub.got[len(e.pub.got)-1].Op != "created" {
		// last write was a Create of C
		t.Errorf("hook ops: %+v", e.pub.got)
	}
}

func TestTaskCreateValidatesAndDefaults(t *testing.T) {
	e := newTaskEnv(t)
	ctx := context.Background()
	bad := []NewTask{
		{},
		{Title: "  "},
		{Title: "x", Status: "bogus"},
		{Title: "x", DueAt: "tomorrow"},
		{Title: "x", ScheduledAt: "2026-13-45"},
	}
	for _, in := range bad {
		if _, err := e.tasks.Create(ctx, in); !errors.Is(err, domain.ErrInvalidInput) {
			t.Errorf("%+v: want ErrInvalidInput, got %v", in, err)
		}
	}
	tk, err := e.tasks.Create(ctx, NewTask{Title: " Buy milk ", DueAt: "2026-12-07T09:00:00+01:00"})
	if err != nil {
		t.Fatal(err)
	}
	if tk.ID == "" || tk.Title != "Buy milk" || tk.Status != domain.TaskInbox || tk.Position != 0 || tk.CompletedAt != nil ||
		tk.DueAt == nil || !tk.DueAt.Equal(time.Date(2026, 12, 7, 8, 0, 0, 0, time.UTC)) || !tk.CreatedAt.Equal(taskNow) {
		t.Fatalf("defaults: %+v", tk)
	}
	// New tasks go to the end of their column.
	b := e.task(t, NewTask{Title: "B"})
	c := e.task(t, NewTask{Title: "C", Status: domain.TaskNext})
	if b.Position != 1 || c.Position != 0 {
		t.Fatalf("append positions: %v %v", b.Position, c.Position)
	}
	// Created straight into done: completed_at set.
	d := e.task(t, NewTask{Title: "D", Status: domain.TaskDone})
	if d.CompletedAt == nil || !d.CompletedAt.Equal(taskNow) {
		t.Fatalf("done on create: %+v", d)
	}
	if len(e.pub.got) == 0 || e.pub.got[0].Kind != "task" || e.pub.got[0].Op != "created" {
		t.Fatalf("change hook: %+v", e.pub.got)
	}
}

func TestTaskCreateReferences(t *testing.T) {
	e := newTaskEnv(t)
	ctx := context.Background()
	if _, err := e.tasks.Create(ctx, NewTask{Title: "x", ProjectID: "ghost"}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("unknown project must be invalid input: %v", err)
	}
	p, _ := e.projects.Create(ctx, NewProject{Name: "P"})
	tk := e.task(t, NewTask{Title: "T", ProjectID: p.ID, AssigneeActorID: "alice", WaitingOnActorID: "bob", Context: "@home", Notes: "n"})
	want := []string{
		"Task:" + tk.ID + "-IN_PROJECT->Project:" + p.ID,
		"Task:" + tk.ID + "-ASSIGNED_TO->Person:alice",
		"Task:" + tk.ID + "-WAITING_ON->Person:bob",
	}
	if strings.Join(e.graph.edges, "|") != strings.Join(want, "|") || e.graph.nodes[tk.ID] != "Task" {
		t.Fatalf("graph: nodes=%v edges=%v", e.graph.nodes, e.graph.edges)
	}
}

func TestTaskGraphIsBestEffort(t *testing.T) {
	e := newTaskEnv(t)
	e.graph.fail = true
	ctx := context.Background()
	p, err := e.projects.Create(ctx, NewProject{Name: "P"})
	if err != nil {
		t.Fatalf("graph failure must not fail project create: %v", err)
	}
	tk, err := e.tasks.Create(ctx, NewTask{Title: "T", ProjectID: p.ID, AssigneeActorID: "a"})
	if err != nil {
		t.Fatalf("graph failure must not fail task create: %v", err)
	}
	if got, _ := e.st.Tasks().FindByID(ctx, tk.ID); got == nil {
		t.Fatal("task must be stored")
	}
}

func TestTaskGraphEdgesOnlyForChangedRefs(t *testing.T) {
	e := newTaskEnv(t)
	ctx := context.Background()
	tk := e.task(t, NewTask{Title: "T", AssigneeActorID: "alice"})
	if len(e.graph.edges) != 1 {
		t.Fatalf("edges: %v", e.graph.edges)
	}
	// Retitling does not duplicate the edge.
	if _, err := e.tasks.Update(ctx, tk.ID, TaskPatch{Title: ptr("T2")}); err != nil {
		t.Fatal(err)
	}
	if len(e.graph.edges) != 1 {
		t.Fatalf("unchanged assignee must not re-link: %v", e.graph.edges)
	}
	if _, err := e.tasks.Update(ctx, tk.ID, TaskPatch{AssigneeActorID: ptr("bob")}); err != nil {
		t.Fatal(err)
	}
	if len(e.graph.edges) != 2 || !strings.HasSuffix(e.graph.edges[1], "ASSIGNED_TO->Person:bob") {
		t.Fatalf("new assignee must link: %v", e.graph.edges)
	}
}

func TestTaskUpdateFieldsAndClearing(t *testing.T) {
	e := newTaskEnv(t)
	ctx := context.Background()
	p, _ := e.projects.Create(ctx, NewProject{Name: "P"})
	tk := e.task(t, NewTask{Title: "T", ProjectID: p.ID, AssigneeActorID: "a", WaitingOnActorID: "w", Context: "@x", DueAt: "2026-12-10T00:00:00Z", ScheduledAt: "2026-12-09T00:00:00Z"})
	if _, err := e.tasks.Update(ctx, "missing", TaskPatch{Title: ptr("x")}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
	for _, patch := range []TaskPatch{
		{Title: ptr("")}, {Status: ptr(domain.TaskStatus("zzz"))}, {DueAt: ptr("nope")}, {ScheduledAt: ptr("nope")},
		{ProjectID: ptr("ghost")}, {Position: ptr(nan())},
	} {
		if _, err := e.tasks.Update(ctx, tk.ID, patch); !errors.Is(err, domain.ErrInvalidInput) {
			t.Errorf("%+v: want ErrInvalidInput, got %v", patch, err)
		}
	}
	got, err := e.tasks.Update(ctx, tk.ID, TaskPatch{Title: ptr("T2"), Notes: ptr("notes"), Context: ptr("@y"), DueAt: ptr("2026-12-11T00:00:00Z")})
	if err != nil || got.Title != "T2" || got.Notes != "notes" || got.Context != "@y" || got.DueAt.Day() != 11 || got.ProjectID != p.ID {
		t.Fatalf("update: %+v %v", got, err)
	}
	// Empty string clears optional fields.
	got, err = e.tasks.Update(ctx, tk.ID, TaskPatch{ProjectID: ptr(""), AssigneeActorID: ptr(""), WaitingOnActorID: ptr(""), DueAt: ptr(""), ScheduledAt: ptr("")})
	if err != nil || got.ProjectID != "" || got.AssigneeActorID != "" || got.WaitingOnActorID != "" || got.DueAt != nil || got.ScheduledAt != nil {
		t.Fatalf("clear: %+v %v", got, err)
	}
	if g, err := e.tasks.Get(ctx, tk.ID); err != nil || g.Title != "T2" {
		t.Fatalf("get: %+v %v", g, err)
	}
	if _, err := e.tasks.Get(ctx, "missing"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("get missing: %v", err)
	}
	last := e.pub.got[len(e.pub.got)-1]
	if last.Kind != "task" || last.Op != "updated" || last.ID != tk.ID {
		t.Errorf("hook: %+v", last)
	}
}

func TestTaskMoveSemantics(t *testing.T) {
	e := newTaskEnv(t)
	ctx := context.Background()
	for _, title := range []string{"a", "b", "c"} {
		e.task(t, NewTask{Title: title, Status: domain.TaskNext})
	}
	x := e.task(t, NewTask{Title: "x", Status: domain.TaskInbox})
	if got := order(t, e, domain.TaskNext); got != "a,b,c" {
		t.Fatalf("initial: %s", got)
	}
	move := func(id string, st domain.TaskStatus, pos float64) *domain.Task {
		t.Helper()
		tk, err := e.tasks.Move(ctx, id, st, pos)
		if err != nil {
			t.Fatalf("move: %v", err)
		}
		return tk
	}
	// Into the middle of another column.
	moved := move(x.ID, domain.TaskNext, 1)
	if moved.Status != domain.TaskNext || moved.Position != 1 {
		t.Fatalf("moved: %+v", moved)
	}
	if got := order(t, e, domain.TaskNext); got != "a,x,b,c" {
		t.Fatalf("after insert: %s", got)
	}
	if got := order(t, e, domain.TaskInbox); got != "" {
		t.Fatalf("source column: %q", got)
	}
	// Reorder within a column: x to the end, clamped when too large.
	move(x.ID, domain.TaskNext, 99)
	if got := order(t, e, domain.TaskNext); got != "a,b,c,x" {
		t.Fatalf("to end: %s", got)
	}
	move(x.ID, domain.TaskNext, -5)
	if got := order(t, e, domain.TaskNext); got != "x,a,b,c" {
		t.Fatalf("to start: %s", got)
	}
	move(x.ID, domain.TaskNext, 2.7)
	if got := order(t, e, domain.TaskNext); got != "a,b,x,c" {
		t.Fatalf("fractional floors: %s", got)
	}

	// done sets completed_at; leaving done clears it; staying keeps it.
	done := move(x.ID, domain.TaskDone, 0)
	if done.CompletedAt == nil || !done.CompletedAt.Equal(taskNow) {
		t.Fatalf("done: %+v", done)
	}
	if again := move(x.ID, domain.TaskDone, 0); again.CompletedAt == nil || !again.CompletedAt.Equal(taskNow) {
		t.Fatalf("stay done keeps completed_at: %+v", again)
	}
	if ip := move(x.ID, domain.TaskInProgress, 0); ip.Status != domain.TaskInProgress || ip.CompletedAt != nil {
		t.Fatalf("in progress: %+v", ip)
	}
	move(x.ID, domain.TaskDone, 0)
	back := move(x.ID, domain.TaskSomeday, 0)
	if back.CompletedAt != nil || back.Status != domain.TaskSomeday {
		t.Fatalf("reopen: %+v", back)
	}

	if _, err := e.tasks.Move(ctx, "missing", domain.TaskNext, 0); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
	if _, err := e.tasks.Move(ctx, x.ID, "bogus", 0); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("bad status: %v", err)
	}
	if _, err := e.tasks.Move(ctx, x.ID, domain.TaskNext, nan()); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("NaN position: %v", err)
	}
	last := e.pub.got[len(e.pub.got)-1]
	if last.Op != "moved" || last.ID != x.ID {
		t.Errorf("hook: %+v", last)
	}
}

func TestTaskUpdateStatusAndPosition(t *testing.T) {
	e := newTaskEnv(t)
	ctx := context.Background()
	a := e.task(t, NewTask{Title: "a", Status: domain.TaskNext})
	e.task(t, NewTask{Title: "b", Status: domain.TaskNext})
	x := e.task(t, NewTask{Title: "x"})
	// A status change through PATCH appends to the target column.
	got, err := e.tasks.Update(ctx, x.ID, TaskPatch{Status: ptr(domain.TaskNext)})
	if err != nil || got.Position != 2 || got.Status != domain.TaskNext {
		t.Fatalf("status patch: %+v %v", got, err)
	}
	// Status and position together place it.
	if _, err := e.tasks.Update(ctx, x.ID, TaskPatch{Position: ptr(0.0)}); err != nil {
		t.Fatal(err)
	}
	if got := order(t, e, domain.TaskNext); got != "x,a,b" {
		t.Fatalf("position patch: %s", got)
	}
	done, err := e.tasks.Update(ctx, a.ID, TaskPatch{Status: ptr(domain.TaskDone)})
	if err != nil || done.CompletedAt == nil {
		t.Fatalf("done patch: %+v %v", done, err)
	}
	if got := order(t, e, domain.TaskNext); got != "x,b" {
		t.Errorf("source column is compacted: %s", got)
	}
}

func TestTaskListFilters(t *testing.T) {
	e := newTaskEnv(t)
	ctx := context.Background()
	p, _ := e.projects.Create(ctx, NewProject{Name: "P"})
	e.task(t, NewTask{Title: "in-proj", ProjectID: p.ID, Status: domain.TaskNext, AssigneeActorID: "alice", DueAt: "2026-12-05T00:00:00Z"})
	e.task(t, NewTask{Title: "other", Status: domain.TaskNext, DueAt: "2026-12-20T00:00:00Z"})
	e.task(t, NewTask{Title: "inbox"})
	titles := func(q TaskQuery) string {
		t.Helper()
		list, err := e.tasks.List(ctx, q)
		if err != nil {
			t.Fatalf("%+v: %v", q, err)
		}
		var out []string
		for _, tk := range list {
			out = append(out, tk.Title)
		}
		return strings.Join(out, ",")
	}
	if got := titles(TaskQuery{}); got != "in-proj,inbox,other" && got != "inbox,in-proj,other" && got != "in-proj,other,inbox" {
		// all three present, order is by position then created
		if strings.Count(got, ",") != 2 {
			t.Errorf("all: %s", got)
		}
	}
	if got := titles(TaskQuery{Status: domain.TaskNext}); got != "in-proj,other" {
		t.Errorf("status: %s", got)
	}
	if got := titles(TaskQuery{ProjectID: p.ID}); got != "in-proj" {
		t.Errorf("project: %s", got)
	}
	if got := titles(TaskQuery{Assignee: "alice"}); got != "in-proj" {
		t.Errorf("assignee: %s", got)
	}
	if got := titles(TaskQuery{DueBefore: "2026-12-10T00:00:00Z"}); got != "in-proj" {
		t.Errorf("due before: %s", got)
	}
	if got := titles(TaskQuery{Limit: 1}); strings.Contains(got, ",") {
		t.Errorf("limit: %s", got)
	}
	for _, q := range []TaskQuery{{Status: "bogus"}, {DueBefore: "soon"}} {
		if _, err := e.tasks.List(ctx, q); !errors.Is(err, domain.ErrInvalidInput) {
			t.Errorf("%+v: %v", q, err)
		}
	}
}

func TestChangeHookDefaultsToNoop(t *testing.T) {
	st := memory.NewStore()
	ts := NewTaskService(st.Tasks(), nil)
	if _, err := ts.Create(context.Background(), NewTask{Title: "no graph, no hook"}); err != nil {
		t.Fatal(err)
	}
	NoopChangePublisher{}.PublishChange(context.Background(), ChangeEvent{})
}

func TestTaskServiceStoreErrorsSurface(t *testing.T) {
	ctx := context.Background()
	ts := NewTaskService(failingTasks{}, nil)
	if _, err := ts.Create(ctx, NewTask{Title: "x"}); err == nil || errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("create: %v", err)
	}
	if _, err := ts.Get(ctx, "x"); err == nil || errors.Is(err, domain.ErrNotFound) {
		t.Errorf("get: %v", err)
	}
	if _, err := ts.List(ctx, TaskQuery{}); err == nil {
		t.Error("list")
	}
	if _, err := ts.Update(ctx, "x", TaskPatch{}); err == nil {
		t.Error("update")
	}
	if _, err := ts.Move(ctx, "x", domain.TaskNext, 0); err == nil {
		t.Error("move")
	}
	ps := NewProjectService(failingProjects{}, nil)
	if _, err := ps.Create(ctx, NewProject{Name: "x"}); err == nil {
		t.Error("project create")
	}
	if _, err := ps.Get(ctx, "x"); err == nil || errors.Is(err, domain.ErrNotFound) {
		t.Errorf("project get: %v", err)
	}
	if _, err := ps.List(ctx, "", 0); err == nil {
		t.Error("project list")
	}
	if _, err := ps.Update(ctx, "x", ProjectPatch{}); err == nil {
		t.Error("project update")
	}
}

var errStore = errors.New("store down")

type failingTasks struct{}

func (failingTasks) Save(context.Context, *domain.Task) error                    { return errStore }
func (failingTasks) FindByID(context.Context, string) (*domain.Task, error)      { return nil, errStore }
func (failingTasks) Count(context.Context, repositories.TaskFilter) (int, error) { return 0, errStore }
func (failingTasks) List(context.Context, repositories.TaskFilter) ([]*domain.Task, error) {
	return nil, errStore
}

type failingProjects struct{}

func (failingProjects) Save(context.Context, *domain.Project) error { return errStore }
func (failingProjects) FindByID(context.Context, string) (*domain.Project, error) {
	return nil, errStore
}
func (failingProjects) List(context.Context, domain.ProjectStatus, int) ([]*domain.Project, error) {
	return nil, errStore
}

func TestOverview(t *testing.T) {
	e := newTaskEnv(t)
	ctx := context.Background()
	e.projects.Create(ctx, NewProject{Name: "P1"})
	e.projects.Create(ctx, NewProject{Name: "P2"})
	e.task(t, NewTask{Title: "overdue", Status: domain.TaskNext, DueAt: "2026-12-05T10:00:00Z"})
	e.task(t, NewTask{Title: "today-early", Status: domain.TaskNext, DueAt: "2026-12-06T00:00:00Z"})
	e.task(t, NewTask{Title: "today-late", Status: domain.TaskWaiting, DueAt: "2026-12-06T23:59:59Z"})
	e.task(t, NewTask{Title: "tomorrow", Status: domain.TaskNext, DueAt: "2026-12-07T00:00:00Z"})
	e.task(t, NewTask{Title: "done-overdue", Status: domain.TaskDone, DueAt: "2026-12-01T00:00:00Z"})
	e.task(t, NewTask{Title: "started", Status: domain.TaskInProgress})
	e.task(t, NewTask{Title: "inbox1"})
	e.task(t, NewTask{Title: "inbox2"})
	actors := &fakeActors{list: []*domain.Actor{{ID: "1", Kind: "person"}, {ID: "2", Kind: "agent"}, {ID: "3", Kind: "person"}}}
	ov := NewOverviewService(e.st.Tasks(), e.st.Projects(), actors, pendingCount(4), withClock(func() time.Time { return taskNow }))
	got, err := ov.Overview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := Overview{
		Counts:           OverviewCounts{Inbox: 2, Next: 3, InProgress: 1, Waiting: 1, Someday: 0, Done: 1, Projects: 2, People: 2},
		PendingApprovals: 4, OverdueTasks: 1, DueToday: 2, InboxCount: 2,
	}
	if got != want {
		t.Fatalf("overview:\n got %+v\nwant %+v", got, want)
	}
	// Without an approvals source the count is zero.
	got, err = NewOverviewService(e.st.Tasks(), e.st.Projects(), actors, nil).Overview(ctx)
	if err != nil || got.PendingApprovals != 0 {
		t.Fatalf("nil approvals: %+v %v", got, err)
	}
	for name, ov := range map[string]*OverviewService{
		"tasks":    NewOverviewService(failingTasks{}, e.st.Projects(), actors, nil),
		"projects": NewOverviewService(e.st.Tasks(), failingProjects{}, actors, nil),
		"actors":   NewOverviewService(e.st.Tasks(), e.st.Projects(), &fakeActors{err: errStore}, nil),
		"approval": NewOverviewService(e.st.Tasks(), e.st.Projects(), actors, func(context.Context) (int, error) { return 0, errStore }),
	} {
		if _, err := ov.Overview(ctx); err == nil {
			t.Errorf("%s error must surface", name)
		}
	}
}

func nan() float64 { return math.NaN() }

func pendingCount(n int) PendingApprovalsFunc {
	return func(context.Context) (int, error) { return n, nil }
}

type fakeActors struct {
	list []*domain.Actor
	err  error
}

func (f *fakeActors) FindByName(context.Context, string) (*domain.Actor, error) { return nil, nil }
func (f *fakeActors) Save(context.Context, *domain.Actor) error                 { return nil }
func (f *fakeActors) List(context.Context, int) ([]*domain.Actor, error)        { return f.list, f.err }

func TestTaskCreateDuplicateIDConflicts(t *testing.T) {
	e := newTaskEnv(t)
	ctx := context.Background()
	orig, err := e.tasks.Create(ctx, NewTask{ID: "task-1", Title: "Original"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.tasks.Create(ctx, NewTask{ID: "task-1", Title: "Overwrite"}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("want ErrConflict, got %v", err)
	}
	got, _ := e.st.Tasks().FindByID(ctx, orig.ID)
	if got == nil || got.Title != "Original" {
		t.Fatalf("existing task was overwritten: %+v", got)
	}
}

func TestProjectCreateDuplicateIDConflicts(t *testing.T) {
	e := newTaskEnv(t)
	ctx := context.Background()
	if _, err := e.projects.Create(ctx, NewProject{ID: "p-1", Name: "Original"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.projects.Create(ctx, NewProject{ID: "p-1", Name: "Overwrite"}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("want ErrConflict, got %v", err)
	}
	got, _ := e.st.Projects().FindByID(ctx, "p-1")
	if got == nil || got.Name != "Original" {
		t.Fatalf("existing project was overwritten: %+v", got)
	}
}

func TestTaskMoveSyncsGraphStatus(t *testing.T) {
	e := newTaskEnv(t)
	ctx := context.Background()
	tk := e.task(t, NewTask{Title: "T", Status: domain.TaskNext})
	if _, err := e.tasks.Move(ctx, tk.ID, domain.TaskDone, 0); err != nil {
		t.Fatal(err)
	}
	if got := e.graph.props[tk.ID]["status"]; got != "done" {
		t.Fatalf("graph status after move = %v, want done", got)
	}
}
