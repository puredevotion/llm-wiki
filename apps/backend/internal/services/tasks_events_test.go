package services

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
	"llm-wiki/apps/backend/internal/storage/memory"
)

type downOutbox struct{ memory.Events }

func (downOutbox) Publish(context.Context, *domain.DomainEvent) error {
	return errors.New("outbox down")
}

var _ repositories.EventPublisher = downOutbox{}

type eventEnv struct {
	st       *memory.Store
	projects *ProjectService
	tasks    *TaskService
	ctx      context.Context
}

func newEventEnv(t *testing.T) *eventEnv {
	t.Helper()
	st := memory.NewStore()
	clock := func() time.Time { return taskNow }
	opt := WithDomainEvents(st, st.Events())
	return &eventEnv{
		st:       st,
		projects: NewProjectService(st.Projects(), &recGraph{}, opt, withClock(clock)),
		tasks:    NewTaskService(st.Tasks(), &recGraph{}, opt, withClock(clock)),
		ctx:      WithCall(context.Background(), CallInfo{AgentID: "agent-1", RequestID: "req-1"}),
	}
}

func (e *eventEnv) types(t *testing.T) []string {
	t.Helper()
	pending, err := e.st.Events().Pending(context.Background(), 100, 10)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(pending))
	for i, ev := range pending {
		out[i] = ev.Type
	}
	return out
}

func TestTaskAndProjectWritesPublishDomainEvents(t *testing.T) {
	e := newEventEnv(t)
	p, err := e.projects.Create(e.ctx, NewProject{Name: "Site"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.projects.Update(e.ctx, p.ID, ProjectPatch{Name: ptr("Website")}); err != nil {
		t.Fatal(err)
	}
	task, err := e.tasks.Create(e.ctx, NewTask{Title: "Write", ProjectID: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.tasks.Update(e.ctx, task.ID, TaskPatch{Notes: ptr("n")}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.tasks.Move(e.ctx, task.ID, domain.TaskNext, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := e.tasks.Update(e.ctx, task.ID, TaskPatch{Status: ptr(domain.TaskDone)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.tasks.Move(e.ctx, task.ID, domain.TaskNext, 0); err != nil { // reopened
		t.Fatal(err)
	}
	if _, err := e.tasks.Move(e.ctx, task.ID, domain.TaskDone, 0); err != nil {
		t.Fatal(err)
	}
	want := []string{domain.EventProjectCreated, domain.EventProjectUpdated, domain.EventTaskCreated, domain.EventTaskUpdated,
		domain.EventTaskMoved, domain.EventTaskCompleted, domain.EventTaskMoved, domain.EventTaskCompleted}
	if got := e.types(t); !slices.Equal(got, want) {
		t.Fatalf("event types:\n got %v\nwant %v", got, want)
	}
	pending, _ := e.st.Events().Pending(context.Background(), 100, 10)
	created := pending[2]
	if created.ActorID != "agent-1" || created.RequestID != "req-1" || created.SubjectID != task.ID || created.SubjectKind != "task" ||
		created.PayloadString("title") != "Write" || created.PayloadString("project_id") != p.ID {
		t.Fatalf("created event: %+v %s", created, created.Payload)
	}
	if moved := pending[4]; moved.PayloadString("from_status") != "inbox" || moved.PayloadString("status") != "next" {
		t.Fatalf("moved payload: %s", moved.Payload)
	}
}

func TestWriteRollsBackWhenTheEventCannotBeWritten(t *testing.T) {
	st := memory.NewStore()
	opt := WithDomainEvents(st, downOutbox{st.Events()})
	projects := NewProjectService(st.Projects(), nil, opt)
	tasks := NewTaskService(st.Tasks(), nil, opt)
	ctx := context.Background()

	if _, err := projects.Create(ctx, NewProject{ID: "p1", Name: "x"}); err == nil {
		t.Fatal("project create must fail with the outbox")
	}
	if p, _ := st.Projects().FindByID(ctx, "p1"); p != nil {
		t.Fatalf("project stored without its event: %+v", p)
	}
	if _, err := tasks.Create(ctx, NewTask{ID: "t1", Title: "x"}); err == nil {
		t.Fatal("task create must fail with the outbox")
	}
	if tk, _ := st.Tasks().FindByID(ctx, "t1"); tk != nil {
		t.Fatalf("task stored without its event: %+v", tk)
	}

	// Updates roll back too: seed through a working service, then fail.
	ok := NewTaskService(st.Tasks(), nil)
	seed, err := ok.Create(ctx, NewTask{ID: "t2", Title: "keep"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tasks.Update(ctx, seed.ID, TaskPatch{Title: ptr("changed"), Status: ptr(domain.TaskNext)}); err == nil {
		t.Fatal("update must fail with the outbox")
	}
	if got, _ := st.Tasks().FindByID(ctx, "t2"); got.Title != "keep" || got.Status != domain.TaskInbox {
		t.Fatalf("update not rolled back: %+v", got)
	}
	if _, err := tasks.Move(ctx, seed.ID, domain.TaskDone, 0); err == nil {
		t.Fatal("move must fail with the outbox")
	}
	if got, _ := st.Tasks().FindByID(ctx, "t2"); got.Status != domain.TaskInbox || got.CompletedAt != nil {
		t.Fatalf("move not rolled back: %+v", got)
	}
}

func TestEventsWithoutCallContextHaveNoActor(t *testing.T) {
	e := newEventEnv(t)
	if _, err := e.tasks.Create(context.Background(), NewTask{Title: "anon"}); err != nil {
		t.Fatal(err)
	}
	pending, _ := e.st.Events().Pending(context.Background(), 10, 10)
	if len(pending) != 1 || pending[0].ActorID != "" || pending[0].RequestID != "" {
		t.Fatalf("%+v", pending)
	}
}

func TestProjectorProjectsTaskAndProjectEvents(t *testing.T) {
	st := memory.NewStore()
	graph := &recGraph{}
	tl := NewTimelineService(&mockTimelineRepo{events: map[string]*domain.Event{}}, graph, &mockOpRepo{ops: map[string]*domain.Operation{}})
	p := NewProjector(st.Events(), tl, graph, nil, nil)
	ctx := context.Background()
	at := time.Now().UTC()
	evs := []*domain.DomainEvent{
		{ID: "e1", Type: domain.EventProjectCreated, ActorID: "a1", SubjectID: "proj1", SubjectKind: "project", OccurredAt: at, RequestID: "r1", Payload: payload(map[string]any{"name": "Site"})},
		{ID: "e2", Type: domain.EventTaskCreated, ActorID: "a1", SubjectID: "t1", SubjectKind: "task", OccurredAt: at, RequestID: "r2", Payload: payload(map[string]any{"title": "Write", "status": "inbox", "project_id": "proj1"})},
		{ID: "e3", Type: domain.EventTaskCompleted, ActorID: "h1", SubjectID: "t1", SubjectKind: "task", OccurredAt: at, Payload: payload(map[string]any{"title": "Write", "status": "done"})},
	}
	for _, e := range evs {
		if err := p.Project(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	for _, edge := range []string{
		"Actor:a1-PERFORMED->Action:act_r1", "Action:act_r1-ON->Project:proj1",
		"Actor:a1-PERFORMED->Action:act_r2", "Action:act_r2-ON->Task:t1", "Action:act_r2-ON->Project:proj1",
		"Actor:h1-PERFORMED->Action:act_e3", "Action:act_e3-ON->Task:t1",
	} {
		if !slices.Contains(graph.edges, edge) {
			t.Errorf("missing edge %s in %v", edge, graph.edges)
		}
	}
	if graph.nodes["t1"] != "Task" || graph.props["t1"]["status"] != "done" {
		t.Errorf("task node: %v %v", graph.nodes["t1"], graph.props["t1"])
	}
}
