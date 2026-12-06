package services

import (
	"context"
	"strings"
	"testing"

	"llm-wiki/apps/backend/internal/domain"
)

func TestProjectFeedImportedAndCompanyEvents(t *testing.T) {
	e := newProjEnv(t)
	ctx := context.Background()
	e.publish(t, &domain.DomainEvent{ID: "f1", Type: domain.EventFeedImported, ActorID: "claude", RequestID: "req-f",
		SubjectID: "proj_feed", SubjectKind: "project",
		Payload: payload(map[string]any{"feed": "CRE Weekly", "created_events": 3, "updated_events": 0})})
	e.publish(t, &domain.DomainEvent{ID: "c1", Type: domain.EventCompanyCreated, ActorID: "claude", RequestID: "req-f",
		SubjectID: "co_rabo", SubjectKind: "company", Payload: payload(map[string]any{"name": "Rabobank"})})
	e.publish(t, &domain.DomainEvent{ID: "c2", Type: domain.EventCompanyUpdated, ActorID: "claude",
		SubjectID: "co_rabo", SubjectKind: "company", Payload: payload(map[string]any{"name": "Rabobank"})})
	if n, failed := e.p.RunOnce(ctx); n != 3 || failed != 0 {
		t.Fatalf("projected %d failed %d", n, failed)
	}
	// One timeline log entry for the import ("who imported what") ...
	feed := e.timeline.events["evt_f1"]
	if feed == nil || feed.Kind != domain.EventLog || !strings.Contains(feed.Title, `Claude imported feed "CRE Weekly" (3 new`) {
		t.Fatalf("feed timeline entry: %+v", feed)
	}
	// ... but company changes are graph-only, so a big import does not flood
	// the timeline (and news events are never re-recorded by the projector).
	if e.timeline.events["evt_c1"] != nil || e.timeline.events["evt_c2"] != nil {
		t.Fatal("company events must not reach the timeline")
	}
	for _, want := range [][5]string{
		{"claude", "Actor", "act_req-f", "Action", "PERFORMED"},
		{"act_req-f", "Action", "proj_feed", "Project", "ON"},
		{"act_req-f", "Action", "co_rabo", "Company", "ON"},
		{"act_c2", "Action", "co_rabo", "Company", "ON"},
	} {
		if !e.hasEdge(want[0], want[1], want[2], want[3], want[4]) {
			t.Fatalf("missing edge %v in %v", want, e.edgeSet())
		}
	}
	if e.graph.nodes["co_rabo"] != "Company" || e.graph.nodes["proj_feed"] != "Project" {
		t.Fatalf("nodes: %v", e.graph.nodes)
	}
}
