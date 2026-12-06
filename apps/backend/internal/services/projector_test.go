package services

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sort"
	"strings"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/storage/memory"
)

type projEnv struct {
	p        *Projector
	st       *memory.Store
	graph    *mockGraphRepo
	timeline *mockTimelineRepo
	actors   *memActors
}

func newProjEnv(t *testing.T) *projEnv {
	st := memory.NewStore()
	graph := &mockGraphRepo{nodes: map[string]string{}}
	tl := &mockTimelineRepo{events: map[string]*domain.Event{}}
	actors := &memActors{}
	timeline := NewTimelineService(tl, graph, &mockOpRepo{ops: map[string]*domain.Operation{}})
	lookup := func(_ context.Context, id string) (*domain.Agent, error) {
		switch id {
		case "claude":
			return &domain.Agent{ID: "claude", Name: "Claude", Kind: domain.AgentMachine}, nil
		case "owner":
			return &domain.Agent{ID: "owner", Name: "owner", Kind: domain.AgentHuman}, nil
		}
		return nil, nil
	}
	p := NewProjector(st.Events(), timeline, graph, lookup, slog.New(slog.NewTextHandler(io.Discard, nil)))
	p.WithActors(actors)
	return &projEnv{p: p, st: st, graph: graph, timeline: tl, actors: actors}
}

func (e *projEnv) publish(t *testing.T, ev *domain.DomainEvent) {
	t.Helper()
	if ev.OccurredAt.IsZero() {
		ev.OccurredAt = time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	}
	if err := e.st.Events().Publish(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
}

func (e *projEnv) edgeSet() []string {
	seen := map[string]bool{}
	for _, x := range e.graph.edges {
		seen[x] = true
	}
	var out []string
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (e *projEnv) hasEdge(from, fromL, to, toL, rel string) bool {
	want := strings.Join([]string{from, fromL, to, toL, rel}, ":")
	for _, x := range e.graph.edges {
		if x == want {
			return true
		}
	}
	return false
}

func payload(m map[string]any) json.RawMessage { b, _ := json.Marshal(m); return b }

func TestProjectToolCalled(t *testing.T) {
	e := newProjEnv(t)
	e.publish(t, &domain.DomainEvent{ID: "e1", Type: domain.EventAgentToolCalled, ActorID: "claude", SubjectID: "kb.search", SubjectKind: "tool", RequestID: "r1",
		Payload: payload(map[string]any{"tool": "kb.search", "capability": "kb.search:read", "decision": "allow", "result": "ok"})})
	n, failed := e.p.RunOnce(context.Background())
	if n != 1 || failed != 0 {
		t.Fatalf("processed=%d failed=%d", n, failed)
	}
	if e.graph.nodes["claude"] != "Actor" || e.graph.nodes["act_r1"] != "Action" {
		t.Fatalf("nodes: %+v", e.graph.nodes)
	}
	if !e.hasEdge("claude", "Actor", "act_r1", "Action", "PERFORMED") {
		t.Fatalf("edges: %v", e.edgeSet())
	}
	tl := e.timeline.events["evt_e1"]
	if tl == nil || tl.Kind != domain.EventLog || tl.CreatedBy != "claude" || tl.Metadata["request_id"] != "r1" || tl.Metadata["capability"] != "kb.search:read" || tl.Metadata["decision"] != "allow" {
		t.Fatalf("timeline: %+v", tl)
	}
	if tl.OccurredAt == nil || !tl.OccurredAt.Equal(time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)) || !strings.Contains(tl.Title, "Claude") {
		t.Fatalf("timeline time/title: %+v", tl)
	}
	if e.actors.saved["claude"] == nil || e.actors.saved["claude"].Kind != "agent" {
		t.Fatalf("actor row must exist before the timeline references it: %+v", e.actors.saved)
	}
	row, _ := e.st.Events().Get(context.Background(), "e1")
	if row.PublishedAt == nil {
		t.Fatal("event must be marked published")
	}
}

func TestProjectApprovalLifecycle(t *testing.T) {
	e := newProjEnv(t)
	e.publish(t, &domain.DomainEvent{ID: "a", Type: domain.EventApprovalRequested, ActorID: "claude", SubjectID: "ap1", SubjectKind: "approval", RequestID: "r1",
		Payload: payload(map[string]any{"tool": "kb.ingest_summary", "agent_id": "claude"})})
	e.publish(t, &domain.DomainEvent{ID: "b", Type: domain.EventApprovalDecided, ActorID: "owner", SubjectID: "ap1", SubjectKind: "approval",
		Payload: payload(map[string]any{"decision": "approved", "tool": "kb.ingest_summary", "agent_id": "claude"})})
	e.publish(t, &domain.DomainEvent{ID: "c", Type: domain.EventApprovalExecuted, ActorID: "owner", SubjectID: "ap1", SubjectKind: "approval",
		Payload: payload(map[string]any{"decision": "approved", "result": "ok", "tool": "kb.ingest_summary", "agent_id": "claude"})})
	if n, failed := e.p.RunOnce(context.Background()); n != 3 || failed != 0 {
		t.Fatalf("processed=%d failed=%d", n, failed)
	}
	for _, edge := range [][5]string{
		{"claude", "Actor", "act_r1", "Action", "PERFORMED"},
		{"act_r1", "Action", "ap1", "Approval", "REQUESTED_APPROVAL"},
		{"owner", "Actor", "ap1", "Approval", "DECIDED"},
		{"ap1", "Approval", "act_exec_ap1", "Action", "EXECUTED_AS"},
		{"claude", "Actor", "act_exec_ap1", "Action", "PERFORMED"},
	} {
		if !e.hasEdge(edge[0], edge[1], edge[2], edge[3], edge[4]) {
			t.Errorf("missing edge %v in %v", edge, e.edgeSet())
		}
	}
	if e.timeline.events["evt_b"].Kind != domain.EventDecision || e.timeline.events["evt_c"].Kind != domain.EventDecision || e.timeline.events["evt_a"].Kind != domain.EventLog {
		t.Fatalf("kinds: %v %v %v", e.timeline.events["evt_a"].Kind, e.timeline.events["evt_b"].Kind, e.timeline.events["evt_c"].Kind)
	}
	if e.graph.nodes["owner"] != "Actor" || e.graph.nodes["ap1"] != "Approval" {
		t.Fatalf("nodes: %+v", e.graph.nodes)
	}
}

func TestProjectExpiryIsDecidedBySystem(t *testing.T) {
	e := newProjEnv(t)
	e.publish(t, &domain.DomainEvent{ID: "x", Type: domain.EventApprovalDecided, ActorID: SystemDecider, SubjectID: "ap2", SubjectKind: "approval",
		Payload: payload(map[string]any{"decision": "expired", "tool": "t", "agent_id": "claude"})})
	if n, failed := e.p.RunOnce(context.Background()); n != 1 || failed != 0 {
		t.Fatalf("processed=%d failed=%d", n, failed)
	}
	if !e.hasEdge(SystemDecider, "Actor", "ap2", "Approval", "DECIDED") || e.timeline.events["evt_x"].CreatedBy != "" {
		t.Fatalf("edges %v timeline %+v", e.edgeSet(), e.timeline.events["evt_x"])
	}
}

func TestProjectAgentCreatedRevokedAndIngested(t *testing.T) {
	e := newProjEnv(t)
	e.publish(t, &domain.DomainEvent{ID: "c1", Type: domain.EventAgentCreated, ActorID: "owner", SubjectID: "ag1", SubjectKind: "agent",
		Payload: payload(map[string]any{"name": "worker", "kind": "machine"})})
	e.publish(t, &domain.DomainEvent{ID: "r1", Type: domain.EventAgentRevoked, ActorID: "owner", SubjectID: "ag1", SubjectKind: "agent"})
	e.publish(t, &domain.DomainEvent{ID: "i1", Type: domain.EventKnowledgeIngested, ActorID: "claude", SubjectID: "z1", SubjectKind: "zettel", RequestID: "q1",
		Payload: payload(map[string]any{"title": "Summary: Alpha", "source_id": "s1", "project_id": "prj_Alpha", "topic_ids": []string{"t1", "t2"}})})
	if n, failed := e.p.RunOnce(context.Background()); n != 3 || failed != 0 {
		t.Fatalf("processed=%d failed=%d", n, failed)
	}
	if e.graph.nodes["ag1"] != "Actor" || !e.hasEdge("owner", "Actor", "ag1", "Actor", "CREATED") {
		t.Fatalf("created: %v", e.edgeSet())
	}
	if !e.hasEdge("owner", "Actor", "act_r1", "Action", "PERFORMED") || !e.hasEdge("act_r1", "Action", "ag1", "Actor", "ON") {
		t.Fatalf("revoked: %v", e.edgeSet())
	}
	for _, edge := range [][5]string{
		{"claude", "Actor", "act_q1", "Action", "PERFORMED"},
		{"act_q1", "Action", "z1", "Zettel", "ON"},
		{"act_q1", "Action", "s1", "Source", "ON"},
		{"act_q1", "Action", "prj_Alpha", "Project", "ON"},
		{"act_q1", "Action", "t1", "Topic", "ON"},
		{"act_q1", "Action", "t2", "Topic", "ON"},
	} {
		if !e.hasEdge(edge[0], edge[1], edge[2], edge[3], edge[4]) {
			t.Errorf("missing edge %v in %v", edge, e.edgeSet())
		}
	}
}

func TestProjectionIsIdempotent(t *testing.T) {
	e := newProjEnv(t)
	ev := &domain.DomainEvent{ID: "e1", Type: domain.EventAgentToolCalled, ActorID: "claude", RequestID: "r1", Payload: payload(map[string]any{"tool": "t"})}
	e.publish(t, ev)
	ctx := context.Background()
	if err := e.p.Project(ctx, ev); err != nil {
		t.Fatal(err)
	}
	before := len(e.timeline.events)
	nodes := len(e.graph.nodes)
	// Re-running an already projected event (crash before MarkPublished).
	if err := e.p.Project(ctx, ev); err != nil {
		t.Fatal(err)
	}
	if len(e.timeline.events) != before || len(e.graph.nodes) != nodes {
		t.Fatalf("timeline %d->%d nodes %d->%d", before, len(e.timeline.events), nodes, len(e.graph.nodes))
	}
	if n, _ := e.p.RunOnce(ctx); n != 1 {
		t.Fatalf("pending event still processed once: %d", n)
	}
	if n, _ := e.p.RunOnce(ctx); n != 0 {
		t.Fatalf("published events are not reprocessed: %d", n)
	}
}

func TestProjectorRetriesThenGivesUp(t *testing.T) {
	e := newProjEnv(t)
	e.graph.fail = true
	e.publish(t, &domain.DomainEvent{ID: "e1", Type: domain.EventAgentToolCalled, ActorID: "claude", RequestID: "r1", Payload: payload(map[string]any{"tool": "t"})})
	e.p.maxAttempts = 2
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if n, failed := e.p.RunOnce(ctx); n != 0 || failed != 1 {
			t.Fatalf("run %d: processed=%d failed=%d", i, n, failed)
		}
	}
	row, _ := e.st.Events().Get(ctx, "e1")
	if row.Attempts != 2 || row.LastError == "" || row.PublishedAt != nil {
		t.Fatalf("bookkeeping: %+v", row)
	}
	e.graph.fail = false
	if n, failed := e.p.RunOnce(ctx); n != 0 || failed != 0 {
		t.Fatalf("events past max attempts are parked: processed=%d failed=%d", n, failed)
	}
	// An operator resets the attempts: the event recovers.
	e.p.maxAttempts = 3
	if n, _ := e.p.RunOnce(ctx); n != 1 {
		t.Fatalf("recovered: %d", n)
	}
}

func TestProjectorOneBadEventDoesNotBlockOthers(t *testing.T) {
	e := newProjEnv(t)
	e.publish(t, &domain.DomainEvent{ID: "bad", Type: domain.EventAgentToolCalled, ActorID: "claude", RequestID: "r1", Payload: payload(map[string]any{"tool": "t"})})
	e.graph.failLabel = "Action"
	e.publish(t, &domain.DomainEvent{ID: "good", Type: domain.EventAgentCreated, ActorID: "owner", SubjectID: "ag", SubjectKind: "agent", Payload: payload(map[string]any{"name": "n"})})
	if n, failed := e.p.RunOnce(context.Background()); n != 1 || failed != 1 {
		t.Fatalf("processed=%d failed=%d", n, failed)
	}
}

func TestProjectUnknownTypeStillGetsTimelineEntry(t *testing.T) {
	e := newProjEnv(t)
	e.publish(t, &domain.DomainEvent{ID: "u", Type: "task.created", ActorID: "claude", Payload: payload(map[string]any{})})
	if n, failed := e.p.RunOnce(context.Background()); n != 1 || failed != 0 {
		t.Fatalf("processed=%d failed=%d", n, failed)
	}
	if e.timeline.events["evt_u"] == nil {
		t.Fatal("open event types are recorded on the timeline")
	}
}

func TestProjectorErrorsSurface(t *testing.T) {
	e := newProjEnv(t)
	e.timeline.fail = true
	ev := &domain.DomainEvent{ID: "e1", Type: domain.EventAgentToolCalled, ActorID: "claude", Payload: payload(map[string]any{})}
	if err := e.p.Project(context.Background(), ev); err == nil {
		t.Fatal("timeline failure must surface")
	}
	e.timeline.fail = false
	e.actors.fail = true
	if err := e.p.Project(context.Background(), ev); err == nil {
		t.Fatal("actor save failure must surface")
	}
	e.actors.fail = false
	e.p.lookup = func(context.Context, string) (*domain.Agent, error) { return nil, errors.New("lookup down") }
	if err := e.p.Project(context.Background(), ev); err == nil {
		t.Fatal("lookup failure must surface")
	}
}

func TestProjectorRunStopsOnContextCancel(t *testing.T) {
	e := newProjEnv(t)
	e.p.interval = 5 * time.Millisecond
	e.publish(t, &domain.DomainEvent{ID: "e1", Type: domain.EventAgentToolCalled, ActorID: "claude", RequestID: "r1", Payload: payload(map[string]any{"tool": "t"})})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.p.Run(ctx); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if row, _ := e.st.Events().Get(context.Background(), "e1"); row != nil && row.PublishedAt != nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run must return after the context is cancelled")
	}
	if row, _ := e.st.Events().Get(context.Background(), "e1"); row.PublishedAt == nil {
		t.Fatal("event was not projected by the loop")
	}
}

func TestProjectorRunOnceHonoursCancelledContext(t *testing.T) {
	e := newProjEnv(t)
	e.publish(t, &domain.DomainEvent{ID: "e1", Type: domain.EventAgentToolCalled, ActorID: "claude", Payload: payload(map[string]any{})})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if n, failed := e.p.RunOnce(ctx); n != 0 || failed != 0 {
		t.Fatalf("cancelled: processed=%d failed=%d", n, failed)
	}
}
