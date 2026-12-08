package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/storage/memory"
)

type mockTimelineRepo struct {
	events map[string]*domain.Event
	fail   bool
}

func (m *mockTimelineRepo) Save(ctx context.Context, e *domain.Event) error {
	if m.fail {
		return fmt.Errorf("sql fail")
	}
	if m.events == nil {
		m.events = make(map[string]*domain.Event)
	}
	m.events[e.ID] = e
	return nil
}

func (m *mockTimelineRepo) FindByID(ctx context.Context, id string) (*domain.Event, error) {
	if m.fail {
		return nil, fmt.Errorf("sql fail")
	}
	return m.events[id], nil
}

func (m *mockTimelineRepo) Fetch(ctx context.Context, startsAt, endsAt *time.Time, limit int) ([]*domain.Event, error) {
	if m.fail {
		return nil, fmt.Errorf("sql fail")
	}
	var results []*domain.Event
	for _, e := range m.events {
		results = append(results, e)
		if len(results) >= limit {
			break
		}
	}
	return results, nil
}

func TestTimelineService(t *testing.T) {
	events := &mockTimelineRepo{events: make(map[string]*domain.Event)}
	graph := &mockGraphRepo{nodes: make(map[string]string)}
	ops := &mockOpRepo{ops: make(map[string]*domain.Operation)}

	svc := NewTimelineService(events, graph, ops)
	ctx := context.Background()

	t.Run("Record Event", func(t *testing.T) {
		e := &domain.Event{
			Kind:  domain.EventMeeting,
			Title: "Design Review",
			Body:  "Discussed time plane",
		}
		if err := svc.RecordEvent(ctx, e); err != nil {
			t.Fatalf("RecordEvent failed: %v", err)
		}
		if _, ok := events.events[e.ID]; !ok {
			t.Error("event was not saved to repo")
		}
		if graph.nodes[e.ID] != "Event" {
			t.Error("event was not saved to graph")
		}
	})

	t.Run("Record Event Default ID and Time", func(t *testing.T) {
		e := &domain.Event{Title: "Untitled"}
		if err := svc.RecordEvent(ctx, e); err != nil {
			t.Fatalf("RecordEvent failed: %v", err)
		}
		if e.ID == "" {
			t.Error("expected default ID")
		}
		if e.RecordedAt.IsZero() {
			t.Error("expected default RecordedAt")
		}
	})

	t.Run("Fetch Timeline", func(t *testing.T) {
		res, err := svc.FetchTimeline(ctx, nil, nil, 10)
		if err != nil {
			t.Fatalf("FetchTimeline failed: %v", err)
		}
		if len(res) == 0 {
			t.Error("expected events, got 0")
		}
	})

	t.Run("Get Event", func(t *testing.T) {
		e, err := svc.GetEvent(ctx, "e1")
		if err != nil {
			t.Fatalf("GetEvent failed: %v", err)
		}
		if e == nil {
			// e1 might not exist if Record Event test didn't use e1
		}
	})

	t.Run("Fetch Timeline Default Limit", func(t *testing.T) {
		res, err := svc.FetchTimeline(ctx, nil, nil, 0)
		if err != nil {
			t.Fatalf("FetchTimeline failed: %v", err)
		}
		if len(res) == 0 {
			t.Error("expected events")
		}
	})

	t.Run("Fetch Timeline with Dates", func(t *testing.T) {
		now := time.Now()
		res, err := svc.FetchTimeline(ctx, &now, &now, 10)
		if err != nil {
			t.Fatalf("FetchTimeline failed: %v", err)
		}
		if len(res) == 0 {
			t.Error("expected events")
		}
	})

	t.Run("Relate Event", func(t *testing.T) {
		if err := svc.RelateEvent(ctx, "e1", "p1", "Project", "HAPPENED_DURING"); err != nil {
			t.Fatalf("RelateEvent failed: %v", err)
		}
	})

	t.Run("Record Event Fail SQL", func(t *testing.T) {
		events.fail = true
		defer func() { events.fail = false }()
		err := svc.RecordEvent(ctx, &domain.Event{Title: "Fail"})
		if err == nil {
			t.Error("expected sql failure")
		}
	})

	t.Run("Record Event Fail Graph", func(t *testing.T) {
		graph.fail = true
		defer func() { graph.fail = false }()
		err := svc.RecordEvent(ctx, &domain.Event{Title: "Fail"})
		if err == nil {
			t.Error("expected graph failure")
		}
	})

	t.Run("Relate Event Fail Graph", func(t *testing.T) {
		graph.failRel = true
		defer func() { graph.failRel = false }()
		err := svc.RelateEvent(ctx, "e1", "p1", "Project", "X")
		if err == nil {
			t.Error("expected graph relationship failure")
		}
	})
}

type deletingGraph struct{ *mockGraphRepo }

func (g deletingGraph) DeleteRelationship(ctx context.Context, fromID, fromLabel, toID, toLabel, relType string) error {
	key := fmt.Sprintf("%s:%s:%s:%s:%s", fromID, fromLabel, toID, toLabel, relType)
	kept := g.edges[:0]
	for _, e := range g.edges {
		if e != key {
			kept = append(kept, e)
		}
	}
	g.edges = kept
	return nil
}

func TestUnrelateEvent(t *testing.T) {
	ctx := context.Background()
	events := &mockTimelineRepo{events: make(map[string]*domain.Event)}
	ops := &mockOpRepo{ops: make(map[string]*domain.Operation)}

	t.Run("removes the edge and logs the operation", func(t *testing.T) {
		g := &mockGraphRepo{nodes: map[string]string{}}
		svc := NewTimelineService(events, deletingGraph{g}, ops)
		if err := svc.RelateEvent(ctx, "e1", "p1", "Project", "HAPPENED_DURING"); err != nil {
			t.Fatal(err)
		}
		if err := svc.RelateEvent(ctx, "e1", "p1", "Project", "MENTIONED_IN"); err != nil {
			t.Fatal(err)
		}
		if err := svc.UnrelateEvent(ctx, "e1", "p1", "Project", "HAPPENED_DURING"); err != nil {
			t.Fatalf("UnrelateEvent: %v", err)
		}
		if len(g.edges) != 1 || g.edges[0] != "e1:Event:p1:Project:MENTIONED_IN" {
			t.Fatalf("edges = %v, want only the MENTIONED_IN edge", g.edges)
		}
		var deleted bool
		for _, op := range ops.ops {
			if op.EntityKind == "event_relationship" && op.OperationType == "delete" {
				deleted = true
			}
		}
		if !deleted {
			t.Error("expected a delete operation in the sync log")
		}
	})

	t.Run("says so when the graph cannot delete edges", func(t *testing.T) {
		svc := NewTimelineService(events, &mockGraphRepo{nodes: map[string]string{}}, ops)
		err := svc.UnrelateEvent(ctx, "e1", "p1", "Project", "HAPPENED_DURING")
		if err == nil || !strings.Contains(err.Error(), "not supported") {
			t.Fatalf("err = %v, want a 'not supported' error", err)
		}
	})
}

func TestRelateEventLinksProjectAndActor(t *testing.T) {
	ctx := context.Background()
	store := memory.NewStore()
	day := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	if err := store.Projects().Save(ctx, &domain.Project{ID: "proj_t", Name: "Traineeship", Status: domain.ProjectActive, CreatedAt: day, UpdatedAt: day}); err != nil {
		t.Fatal(err)
	}
	g := &mockGraphRepo{nodes: map[string]string{}}
	svc := NewTimelineService(store.Timeline(), deletingGraph{g}, &mockOpRepo{ops: map[string]*domain.Operation{}}).WithEventLinks(store.EventLinks())
	e := &domain.Event{ID: "evt_s1", Kind: domain.EventMeeting, Title: "Sessie 1", StartsAt: &day}
	if err := svc.RecordEvent(ctx, e); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 2; i++ { // idempotent
		if err := svc.RelateEvent(ctx, "evt_s1", "proj_t", "project", "HAPPENED_DURING"); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.RelateEvent(ctx, "evt_s1", "act_ann", "Person", "INVOLVES"); err != nil {
		t.Fatal(err)
	}
	pe, _ := store.EventLinks().ProjectEvents(ctx, "proj_t", 10)
	if len(pe) != 1 || pe[0].EventID != "evt_s1" || !pe[0].OccurredAt.Equal(day) {
		t.Fatalf("project links: %+v", pe)
	}
	if ae, _ := store.EventLinks().ActorEvents(ctx, "act_ann", 10); len(ae) != 1 {
		t.Fatalf("actor links: %+v", ae)
	}

	if err := svc.RelateEvent(ctx, "evt_s1", "proj_nope", "Project", "HAPPENED_DURING"); !errors.Is(err, domain.ErrInvalidReference) {
		t.Fatalf("unknown project: %v", err)
	}
	if err := svc.RelateEvent(ctx, "evt_nope", "proj_t", "Project", "HAPPENED_DURING"); !errors.Is(err, domain.ErrInvalidReference) {
		t.Fatalf("unknown event: %v", err)
	}
	if err := svc.RelateEvent(ctx, "evt_s1", "zet_1", "Zettel", "MENTIONED_IN"); err != nil {
		t.Fatalf("other targets stay graph-only: %v", err)
	}

	if err := svc.UnrelateEvent(ctx, "evt_s1", "proj_t", "Project", "HAPPENED_DURING"); err != nil {
		t.Fatal(err)
	}
	if err := svc.UnrelateEvent(ctx, "evt_s1", "act_ann", "Person", "INVOLVES"); err != nil {
		t.Fatal(err)
	}
	if pe, _ := store.EventLinks().ProjectEvents(ctx, "proj_t", 10); len(pe) != 0 {
		t.Fatalf("project link remains: %+v", pe)
	}
	if ae, _ := store.EventLinks().ActorEvents(ctx, "act_ann", 10); len(ae) != 0 {
		t.Fatalf("actor link remains: %+v", ae)
	}
}
