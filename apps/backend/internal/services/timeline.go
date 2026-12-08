package services

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

type TimelineService struct {
	events repositories.TimelineRepository
	graph  repositories.GraphRepository
	ops    repositories.OperationRepository
	links  repositories.EventLinkRepository
}

// WithEventLinks makes RelateEvent and UnrelateEvent keep the project and person timelines
// (the event_projects and event_actors links) in step with the graph edges.
func (s *TimelineService) WithEventLinks(links repositories.EventLinkRepository) *TimelineService {
	s.links = links
	return s
}

func NewTimelineService(
	events repositories.TimelineRepository,
	graph repositories.GraphRepository,
	ops repositories.OperationRepository,
) *TimelineService {
	return &TimelineService{
		events: events,
		graph:  graph,
		ops:    ops,
	}
}

func (s *TimelineService) RecordEvent(ctx context.Context, e *domain.Event) error {
	if e.ID == "" {
		e.ID = fmt.Sprintf("evt_%d", time.Now().UnixNano())
	}
	if e.RecordedAt.IsZero() {
		e.RecordedAt = time.Now()
	}

	// 1. SQL Save
	if err := s.events.Save(ctx, e); err != nil {
		return fmt.Errorf("failed to save event to sql: %w", err)
	}

	// 2. Graph Save
	props := map[string]any{
		"title": e.Title,
		"kind":  string(e.Kind),
	}
	if err := s.graph.UpsertNode(ctx, e.ID, "Event", props); err != nil {
		return fmt.Errorf("failed to upsert event node: %w", err)
	}

	// 3. Sync Log
	pJSON, _ := json.Marshal(e)
	op := &domain.Operation{
		ID:            "op_evt_" + e.ID, // deterministic: re-recording an event upserts its op
		EntityKind:    "event",
		EntityID:      e.ID,
		OperationType: "upsert",
		Payload:       pJSON,
		Status:        domain.OperationApplied,
		CreatedAt:     time.Now(),
	}
	now := time.Now()
	op.AppliedAt = &now
	return s.ops.Save(ctx, op)
}

func (s *TimelineService) FetchTimeline(ctx context.Context, startsAt, endsAt *time.Time, limit int) ([]*domain.Event, error) {
	if limit <= 0 {
		limit = 50
	}
	return s.events.Fetch(ctx, startsAt, endsAt, limit)
}

func (s *TimelineService) GetEvent(ctx context.Context, id string) (*domain.Event, error) {
	return s.events.FindByID(ctx, id)
}

func (s *TimelineService) RelateEvent(ctx context.Context, eventID, targetID, targetLabel, relType string) error {
	if err := s.linkEntity(ctx, eventID, targetID, targetLabel); err != nil {
		return err
	}
	// Identity relationship in Graph
	// Valid rel types: HAPPENED_DURING, INVOLVES, PRECEDES, FOLLOWS, MENTIONED_IN
	if err := s.graph.CreateRelationship(ctx, eventID, "Event", targetID, targetLabel, relType); err != nil {
		return fmt.Errorf("failed to relate event: %w", err)
	}

	// Sync Log
	return s.logRelOperation(ctx, eventID, targetID, targetLabel, relType)
}

// UnrelateEvent removes a link made with RelateEvent, so a wrong one can be corrected. It needs a
// graph adapter that can delete edges and says so when it cannot.
func (s *TimelineService) UnrelateEvent(ctx context.Context, eventID, targetID, targetLabel, relType string) error {
	del, ok := s.graph.(repositories.RelationshipDeleter)
	if !ok {
		return fmt.Errorf("removing an event relationship is not supported by this graph store")
	}
	if err := del.DeleteRelationship(ctx, eventID, "Event", targetID, targetLabel, relType); err != nil {
		return fmt.Errorf("failed to unrelate event: %w", err)
	}
	if err := s.unlinkEntity(ctx, eventID, targetID, targetLabel); err != nil {
		return err
	}
	return s.logRelOperationAs(ctx, "delete", eventID, targetID, targetLabel, relType)
}

func (s *TimelineService) logRelOperation(ctx context.Context, eventID, targetID, targetLabel, relType string) error {
	return s.logRelOperationAs(ctx, "create", eventID, targetID, targetLabel, relType)
}

func (s *TimelineService) logRelOperationAs(ctx context.Context, opType, eventID, targetID, targetLabel, relType string) error {
	payload := map[string]string{
		"event_id":     eventID,
		"target_id":    targetID,
		"target_label": targetLabel,
		"rel_type":     relType,
	}
	pJSON, _ := json.Marshal(payload)
	op := &domain.Operation{
		ID:            fmt.Sprintf("op_evr_%d", time.Now().UnixNano()),
		EntityKind:    "event_relationship",
		EntityID:      fmt.Sprintf("%s:%s", eventID, targetID),
		OperationType: opType,
		Payload:       pJSON,
		Status:        domain.OperationApplied,
		CreatedAt:     time.Now(),
	}
	now := time.Now()
	op.AppliedAt = &now
	return s.ops.Save(ctx, op)
}

// linkKind maps a graph label to the timeline link it feeds: a Project gets the event on its
// timeline, a Person or Actor too. Other targets stay graph-only.
func linkKind(label string) string {
	switch strings.ToLower(label) {
	case "project":
		return "project"
	case "person", "actor":
		return "actor"
	}
	return ""
}

// eventLinkTime is when the event happened, for ordering a timeline.
func eventLinkTime(e *domain.Event) time.Time {
	switch {
	case e.OccurredAt != nil:
		return *e.OccurredAt
	case e.StartsAt != nil:
		return *e.StartsAt
	}
	return e.RecordedAt
}

func (s *TimelineService) linkEntity(ctx context.Context, eventID, targetID, label string) error {
	kind := linkKind(label)
	if s.links == nil || kind == "" {
		return nil
	}
	e, err := s.events.FindByID(ctx, eventID)
	if err != nil {
		return fmt.Errorf("failed to load event: %w", err)
	}
	if e == nil {
		return fmt.Errorf("%w: event %q", domain.ErrInvalidReference, eventID)
	}
	l := domain.EventLink{EventID: eventID, EntityID: targetID, OccurredAt: eventLinkTime(e)}
	if kind == "project" {
		err = s.links.LinkProject(ctx, l)
	} else {
		err = s.links.LinkActor(ctx, l)
	}
	if err != nil {
		return fmt.Errorf("failed to link event: %w", err)
	}
	return nil
}

func (s *TimelineService) unlinkEntity(ctx context.Context, eventID, targetID, label string) error {
	kind := linkKind(label)
	if s.links == nil || kind == "" {
		return nil
	}
	var err error
	if kind == "project" {
		err = s.links.UnlinkProject(ctx, eventID, targetID)
	} else {
		err = s.links.UnlinkActor(ctx, eventID, targetID)
	}
	if err != nil {
		return fmt.Errorf("failed to unlink event: %w", err)
	}
	return nil
}
