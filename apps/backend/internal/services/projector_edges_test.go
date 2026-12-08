package services

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
	"llm-wiki/apps/backend/internal/storage/memory"
)

// faultyOutbox wraps the memory outbox with switchable failures.
type faultyOutbox struct {
	memory.Events
	pendingErr, publishedErr, failedErr error
}

func (f *faultyOutbox) Pending(ctx context.Context, limit, max int) ([]*domain.DomainEvent, error) {
	if f.pendingErr != nil {
		return nil, f.pendingErr
	}
	return f.Events.Pending(ctx, limit, max)
}

func (f *faultyOutbox) MarkPublished(ctx context.Context, id string, at time.Time) error {
	if f.publishedErr != nil {
		return f.publishedErr
	}
	return f.Events.MarkPublished(ctx, id, at)
}

func (f *faultyOutbox) MarkFailed(ctx context.Context, id, e string) error {
	if f.failedErr != nil {
		return f.failedErr
	}
	return f.Events.MarkFailed(ctx, id, e)
}

var _ repositories.EventOutbox = (*faultyOutbox)(nil)

func TestProjectorOutboxFailuresAreContained(t *testing.T) {
	st := memory.NewStore()
	fo := &faultyOutbox{Events: st.Events()}
	graph := &mockGraphRepo{nodes: map[string]string{}}
	tl := NewTimelineService(&mockTimelineRepo{events: map[string]*domain.Event{}}, graph, &mockOpRepo{ops: map[string]*domain.Operation{}})
	p := NewProjector(fo, tl, graph, nil, nil).WithInterval(-1).WithInterval(time.Millisecond)
	if p.interval != time.Millisecond {
		t.Fatalf("interval: %v", p.interval)
	}
	p.logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := context.Background()
	_ = fo.Publish(ctx, &domain.DomainEvent{ID: "e1", Type: domain.EventAgentToolCalled, ActorID: "x", OccurredAt: time.Now(), Payload: payload(map[string]any{"tool": "t"})})

	fo.pendingErr = errors.New("read down")
	if n, f := p.RunOnce(ctx); n != 0 || f != 0 {
		t.Fatalf("read error: %d %d", n, f)
	}
	fo.pendingErr = nil

	fo.publishedErr = errors.New("write down")
	if n, f := p.RunOnce(ctx); n != 0 || f != 1 {
		t.Fatalf("mark published error counts as failed: %d %d", n, f)
	}
	fo.publishedErr = nil

	graph.fail = true
	fo.failedErr = errors.New("write down")
	if n, f := p.RunOnce(ctx); n != 0 || f != 1 {
		t.Fatalf("mark failed error is logged, event still counted failed: %d %d", n, f)
	}
}

func TestProjectGraphBranches(t *testing.T) {
	e := newProjEnv(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	cases := []*domain.DomainEvent{
		{ID: "n1", Type: domain.EventAgentToolCalled, OccurredAt: at, Payload: payload(map[string]any{"tool": "t"})},                                        // no actor, no request id
		{ID: "n2", Type: domain.EventApprovalDecided, SubjectID: "ap", OccurredAt: at, Payload: payload(map[string]any{"decision": "denied"})},              // no actor
		{ID: "n3", Type: domain.EventApprovalExecuted, ActorID: "owner", SubjectID: "ap", OccurredAt: at, Payload: payload(map[string]any{"result": "ok"})}, // no requester
		{ID: "n4", Type: domain.EventAgentCreated, SubjectID: "ag", OccurredAt: at, Payload: payload(map[string]any{"kind": "human"})},                      // no name, no creator
		{ID: "n5", Type: domain.EventKnowledgeIngested, SubjectID: "z", OccurredAt: at},                                                                     // minimal ingestion
	}
	for _, c := range cases {
		if err := e.p.Project(ctx, c); err != nil {
			t.Fatalf("%s: %v", c.ID, err)
		}
	}
	if e.graph.nodes["ag"] != "Actor" || e.graph.nodes["act_n1"] != "Action" {
		t.Fatalf("nodes: %+v", e.graph.nodes)
	}
	if e.hasEdge("", "Actor", "act_n1", "Action", "PERFORMED") {
		t.Fatal("no actor means no PERFORMED edge")
	}
}

func TestProjectGraphErrorPaths(t *testing.T) {
	at := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	events := []*domain.DomainEvent{
		{ID: "a", Type: domain.EventApprovalRequested, ActorID: "claude", SubjectID: "ap", RequestID: "r", OccurredAt: at, Payload: payload(map[string]any{"tool": "t"})},
		{ID: "b", Type: domain.EventApprovalDecided, ActorID: "owner", SubjectID: "ap", OccurredAt: at, Payload: payload(map[string]any{"decision": "approved"})},
		{ID: "c", Type: domain.EventApprovalExecuted, ActorID: "owner", SubjectID: "ap", OccurredAt: at, Payload: payload(map[string]any{"agent_id": "claude"})},
		{ID: "d", Type: domain.EventAgentCreated, ActorID: "owner", SubjectID: "ag", OccurredAt: at, Payload: payload(map[string]any{"name": "n"})},
		{ID: "e", Type: domain.EventAgentRevoked, ActorID: "owner", SubjectID: "ag", OccurredAt: at},
		{ID: "f", Type: domain.EventKnowledgeIngested, ActorID: "claude", SubjectID: "z", RequestID: "q", OccurredAt: at,
			Payload: payload(map[string]any{"source_id": "s", "project_id": "p", "topic_ids": []string{"t"}})},
	}
	// Specific, asserted failures.
	assertFails := func(name string, mode func(*mockGraphRepo), ev *domain.DomainEvent) {
		t.Helper()
		e := newProjEnv(t)
		mode(e.graph)
		if err := e.p.Project(context.Background(), ev); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	assertFails("requested/approval", func(g *mockGraphRepo) { g.failLabel = "Approval" }, events[0])
	assertFails("requested/edge", func(g *mockGraphRepo) { g.failTo = "Approval" }, events[0])
	assertFails("decided/approval", func(g *mockGraphRepo) { g.failLabel = "Approval" }, events[1])
	assertFails("executed/edge", func(g *mockGraphRepo) { g.failTo = "Action" }, events[2])
	assertFails("executed/action", func(g *mockGraphRepo) { g.failLabel = "Action" }, events[2])
	assertFails("created/edge", func(g *mockGraphRepo) { g.failTo = "Actor" }, events[3])
	assertFails("revoked/action", func(g *mockGraphRepo) { g.failLabel = "Action" }, events[4])
	assertFails("revoked/edge", func(g *mockGraphRepo) { g.failTo = "Actor" }, events[4])
	assertFails("ingested/zettel", func(g *mockGraphRepo) { g.failTo = "Zettel" }, events[5])
	assertFails("ingested/source", func(g *mockGraphRepo) { g.failTo = "Source" }, events[5])
	assertFails("ingested/project", func(g *mockGraphRepo) { g.failTo = "Project" }, events[5])
	assertFails("ingested/topic", func(g *mockGraphRepo) { g.failTo = "Topic" }, events[5])
}
