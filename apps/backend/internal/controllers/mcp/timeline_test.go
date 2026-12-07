package mcp

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/services"
)

func TestTimelineToolHandler(t *testing.T) {
	agentToken := "test-token"
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	events := &mockTimelineRepo{events: make(map[string]*domain.Event)}
	graph := &mockGraphRepo{}
	ops := &mockOpRepo{}

	timeSvc := services.NewTimelineService(events, graph, ops)
	handler := timelineToolHandler(logger, timeSvc, agentToken)

	t.Run("Record Event", func(t *testing.T) {
		input := TimelineInput{
			Token:  "test-token",
			Action: "record_event",
			Event: &EventInput{
				Kind:  "milestone",
				Title: "Beta Launch",
			},
		}
		_, output, err := handler(context.Background(), nil, input)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if output.Status != "event_recorded" {
			t.Errorf("expected event_recorded, got %s", output.Status)
		}
	})

	t.Run("Get Timeline", func(t *testing.T) {
		input := TimelineInput{
			Token:  "test-token",
			Action: "get_timeline",
			Limit:  10,
		}
		_, output, err := handler(context.Background(), nil, input)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if output.Status != "success" {
			t.Errorf("expected success, got %s", output.Status)
		}
	})

	t.Run("Get Timeline with Dates", func(t *testing.T) {
		input := TimelineInput{
			Token:    "test-token",
			Action:   "get_timeline",
			StartsAt: "2026-05-01T00:00:00Z",
			EndsAt:   "2026-05-31T23:59:59Z",
		}
		_, output, err := handler(context.Background(), nil, input)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if output.Status != "success" {
			t.Errorf("expected success, got %s", output.Status)
		}
	})

	t.Run("Get Timeline with Invalid Dates", func(t *testing.T) {
		input := TimelineInput{
			Token:    "test-token",
			Action:   "get_timeline",
			StartsAt: "invalid",
			EndsAt:   "invalid",
		}
		handler(context.Background(), nil, input)
	})

	t.Run("Relate Event", func(t *testing.T) {
		input := TimelineInput{
			Token:      "test-token",
			Action:     "relate_event",
			EventID:    "e1",
			TargetID:   "p1",
			TargetKind: "Project",
			RelType:    "HAPPENED_DURING",
		}
		_, output, err := handler(context.Background(), nil, input)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if output.Status != "relationship_created" {
			t.Errorf("expected relationship_created, got %s", output.Status)
		}
	})

	t.Run("Record Event Fail", func(t *testing.T) {
		events.fail = true
		defer func() { events.fail = false }()
		input := TimelineInput{Token: "test-token", Action: "record_event", Event: &EventInput{}}
		_, _, err := handler(context.Background(), nil, input)
		if err == nil {
			t.Error("expected error")
		}
	})

	t.Run("Get Timeline Fail", func(t *testing.T) {
		events.fail = true
		defer func() { events.fail = false }()
		input := TimelineInput{Token: "test-token", Action: "get_timeline"}
		_, _, err := handler(context.Background(), nil, input)
		if err == nil {
			t.Error("expected error")
		}
	})

	t.Run("Relate Event Fail", func(t *testing.T) {
		graph.failRel = true
		defer func() { graph.failRel = false }()
		input := TimelineInput{Token: "test-token", Action: "relate_event", EventID: "e1", TargetID: "p1"}
		_, _, err := handler(context.Background(), nil, input)
		if err == nil {
			t.Error("expected error")
		}
	})

	t.Run("Unauthorized", func(t *testing.T) {
		input := TimelineInput{Token: "bad"}
		_, _, err := handler(context.Background(), nil, input)
		if err == nil {
			t.Error("expected unauthorized error")
		}
	})

	t.Run("Missing Event Data", func(t *testing.T) {
		input := TimelineInput{Token: "test-token", Action: "record_event"}
		_, _, err := handler(context.Background(), nil, input)
		if err == nil {
			t.Error("expected error for missing event data")
		}
	})

	t.Run("Unsupported Action", func(t *testing.T) {
		input := TimelineInput{Token: "test-token", Action: "bad"}
		_, _, err := handler(context.Background(), nil, input)
		if err == nil {
			t.Error("expected unsupported action error")
		}
	})
}

func TestEventInputValidation(t *testing.T) {
	cases := []struct {
		name    string
		in      EventInput
		wantErr bool
	}{
		{"valid", EventInput{Kind: "meeting", Title: "Sync", OccurredAt: "2026-12-06T10:00:00Z"}, false},
		{"bad kind", EventInput{Kind: "party", Title: "x"}, true},
		{"missing title", EventInput{Kind: "log"}, true},
		{"bad time", EventInput{Kind: "log", Title: "x", StartsAt: "yesterday"}, true},
	}
	for _, c := range cases {
		ev, err := c.in.toDomain()
		if (err != nil) != c.wantErr {
			t.Errorf("%s: err=%v wantErr=%v", c.name, err, c.wantErr)
		}
		if err == nil && ev.Title != c.in.Title {
			t.Errorf("%s: title not carried over", c.name)
		}
	}
}

// An event that syncs with Home Assistant (flagged, or imported from it) cannot be overwritten
// through the agent tool: that would change or move an item in the household calendar without
// the owner. New events, also flagged ones, are still recorded.
func TestRecordEventRefusesToOverwriteHASyncedEvent(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	events := &mockTimelineRepo{events: map[string]*domain.Event{
		"evt_ha_0123456789abcdef": {ID: "evt_ha_0123456789abcdef", Kind: domain.EventMeeting, Title: "Dentist"},
		"evt_flagged":             {ID: "evt_flagged", Kind: domain.EventMeeting, Title: "Bins", Metadata: map[string]any{"ha_calendar": "calendar.house_duties"}},
		"evt_plain":               {ID: "evt_plain", Kind: domain.EventMeeting, Title: "Lunch"},
	}}
	handler := timelineToolHandler(logger, services.NewTimelineService(events, &mockGraphRepo{}, &mockOpRepo{}), "tok")
	record := func(id string, meta map[string]any) error {
		_, _, err := handler(context.Background(), nil, TimelineInput{Token: "tok", Action: "record_event",
			Event: &EventInput{ID: id, Kind: "meeting", Title: "Cancelled", Metadata: meta}})
		return err
	}
	for _, id := range []string{"evt_ha_0123456789abcdef", "evt_flagged"} {
		if err := record(id, map[string]any{"ha_calendar": "calendar.house_duties"}); err == nil {
			t.Errorf("%s: overwrite of a Home Assistant event was accepted", id)
		}
		if err := record(id, nil); err == nil {
			t.Errorf("%s: unflagging overwrite was accepted", id)
		}
	}
	if events.events["evt_flagged"].Title != "Bins" || events.events["evt_ha_0123456789abcdef"].Title != "Dentist" {
		t.Fatal("synced events were changed")
	}
	if err := record("evt_plain", nil); err != nil {
		t.Errorf("plain overwrite: %v", err)
	}
	if err := record("evt_new", map[string]any{"ha_calendar": "calendar.house_duties"}); err != nil {
		t.Errorf("new flagged event: %v", err)
	}
	if err := record("", map[string]any{"ha_calendar": "calendar.house_duties"}); err != nil {
		t.Errorf("new flagged event without id: %v", err)
	}
}
