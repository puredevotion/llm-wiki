package services

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/storage/memory"
)

// onceFailingGraph fails the first upsert of the given label, like a Ladybug
// write conflict, then behaves normally.
type onceFailingGraph struct {
	*mockGraphRepo
	label  string
	failed bool
}

func (g *onceFailingGraph) UpsertNode(ctx context.Context, id, label string, props map[string]any) error {
	if label == g.label && !g.failed {
		g.failed = true
		return errors.New("write conflict")
	}
	return g.mockGraphRepo.UpsertNode(ctx, id, label, props)
}

func TestRetryCompletesAHalfProjectedEvent(t *testing.T) {
	st := memory.NewStore()
	base := &mockGraphRepo{nodes: map[string]string{}}
	graph := &onceFailingGraph{mockGraphRepo: base, label: "Event"}
	tl := &mockTimelineRepo{events: map[string]*domain.Event{}}
	ops := &mockOpRepo{ops: map[string]*domain.Operation{}}
	timeline := NewTimelineService(tl, graph, ops)
	p := NewProjector(st.Events(), timeline, graph, func(context.Context, string) (*domain.Agent, error) { return nil, nil }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ev := &domain.DomainEvent{ID: "k1", Type: domain.EventKnowledgeIngested, ActorID: "claude", SubjectID: "z1", SubjectKind: "zettel",
		OccurredAt: time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC), Payload: payload(map[string]any{"title": "T"})}
	if err := st.Events().Publish(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if n, failed := p.RunOnce(ctx); n != 0 || failed != 1 {
		t.Fatalf("first run processed=%d failed=%d", n, failed)
	}
	if tl.events["evt_k1"] == nil || base.nodes["evt_k1"] != "" {
		t.Fatal("precondition: SQL row written, graph node missing")
	}
	if n, failed := p.RunOnce(ctx); n != 1 || failed != 0 {
		t.Fatalf("retry processed=%d failed=%d", n, failed)
	}
	if base.nodes["evt_k1"] != "Event" {
		t.Fatalf("Event graph node must exist after the retry: %+v", base.nodes)
	}
	if got := tl.events["evt_k1"]; got.Kind != domain.EventLog || got.Metadata["type"] != domain.EventKnowledgeIngested {
		t.Fatalf("ingested events stay on the timeline: %+v", got)
	}
	if ops.ops["op_evt_evt_k1"] == nil {
		t.Fatalf("sync operation must exist after the retry: %+v", ops.ops)
	}
	if err := p.Project(ctx, ev); err != nil {
		t.Fatal(err)
	}
	if len(ops.ops) != 1 || len(tl.events) != 1 {
		t.Fatalf("not idempotent: ops=%d events=%d", len(ops.ops), len(tl.events))
	}
}

func TestAuditDerivedEventsStayOutOfThePublicTimeline(t *testing.T) {
	e := newProjEnv(t)
	types := []string{domain.EventAgentToolCalled, domain.EventApprovalRequested, domain.EventApprovalDecided, domain.EventApprovalExecuted, domain.EventAgentCreated, domain.EventAgentRevoked}
	for i, typ := range types {
		e.publish(t, &domain.DomainEvent{ID: "a" + string(rune('0'+i)), Type: typ, ActorID: "claude", SubjectID: "s", RequestID: "r",
			Payload: payload(map[string]any{"tool": "admin.x", "capability": "admin.agents:manage", "decision": "deny"})})
	}
	if n, failed := e.p.RunOnce(context.Background()); n != len(types) || failed != 0 {
		t.Fatalf("processed=%d failed=%d", n, failed)
	}
	if len(e.timeline.events) != 0 {
		t.Fatalf("audit-derived events must not reach the timeline: %+v", e.timeline.events)
	}
	if e.graph.nodes["act_r"] != "Action" {
		t.Fatalf("graph projection must still happen: %+v", e.graph.nodes)
	}
}
