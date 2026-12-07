package mcp

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/services"
)

type TimelineInput struct {
	Token      string      `json:"token,omitempty" jsonschema:"optional agent api token; not needed when the request carries a Bearer header"`
	Action     string      `json:"action" jsonschema:"record_event, get_timeline, relate_event or unrelate_event"`
	Event      *EventInput `json:"event,omitempty" jsonschema:"required for record_event: the event to record"`
	StartsAt   string      `json:"starts_at,omitempty" jsonschema:"get_timeline only: RFC3339 start of the range"`
	EndsAt     string      `json:"ends_at,omitempty" jsonschema:"get_timeline only: RFC3339 end of the range"`
	Limit      int         `json:"limit,omitempty" jsonschema:"get_timeline only: maximum events to return"`
	EventID    string      `json:"event_id,omitempty" jsonschema:"required for relate_event and unrelate_event: ID of the event"`
	TargetID   string      `json:"target_id,omitempty" jsonschema:"required for relate_event: ID of the entity to link to"`
	TargetKind string      `json:"target_kind,omitempty" jsonschema:"required for relate_event: kind of the target, for example Person, Project, Event, Zettel"`
	RelType    string      `json:"rel_type,omitempty" jsonschema:"required for relate_event: HAPPENED_DURING, INVOLVES, PRECEDES, FOLLOWS or MENTIONED_IN"`
}

// EventInput is the MCP-facing shape of a timeline event.
type EventInput struct {
	ID         string         `json:"id,omitempty" jsonschema:"optional; generated when omitted"`
	Kind       string         `json:"kind" jsonschema:"one of meeting, milestone, task, decision, log, news"`
	Title      string         `json:"title" jsonschema:"short title"`
	Body       string         `json:"body,omitempty" jsonschema:"optional longer description"`
	OccurredAt string         `json:"occurred_at,omitempty" jsonschema:"RFC3339 time for a point-in-time event"`
	StartsAt   string         `json:"starts_at,omitempty" jsonschema:"RFC3339 start for an interval event"`
	EndsAt     string         `json:"ends_at,omitempty" jsonschema:"RFC3339 end for an interval event"`
	CreatedBy  string         `json:"created_by,omitempty" jsonschema:"optional actor ID that recorded the event"`
	Metadata   map[string]any `json:"metadata,omitempty" jsonschema:"optional free-form attributes"`
}

func parseOptionalTime(field, v string) (*time.Time, error) {
	if v == "" {
		return nil, nil
	}
	ts, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return nil, fmt.Errorf("%s must be an RFC3339 timestamp, got %q", field, v)
	}
	return &ts, nil
}

func (e *EventInput) toDomain() (*domain.Event, error) {
	kind := domain.EventKind(e.Kind)
	if !kind.Valid() {
		return nil, fmt.Errorf("event.kind must be one of meeting, milestone, task, decision, log, news")
	}
	if e.Title == "" {
		return nil, fmt.Errorf("event.title is required")
	}
	occurred, err := parseOptionalTime("event.occurred_at", e.OccurredAt)
	if err != nil {
		return nil, err
	}
	starts, err := parseOptionalTime("event.starts_at", e.StartsAt)
	if err != nil {
		return nil, err
	}
	ends, err := parseOptionalTime("event.ends_at", e.EndsAt)
	if err != nil {
		return nil, err
	}
	return &domain.Event{ID: e.ID, Kind: kind, Title: e.Title, Body: e.Body, OccurredAt: occurred, StartsAt: starts, EndsAt: ends, CreatedBy: e.CreatedBy, Metadata: e.Metadata}, nil
}

// checkNotHASynced refuses to overwrite an event that syncs with Home Assistant (flagged with
// metadata.ha_calendar, or imported from it): the next sync run would change or move that item in
// the household calendar without the owner, which is an approve-tier action (ADR 0004). New
// events, flagged ones too, are still recorded.
func checkNotHASynced(ctx context.Context, timeSvc *services.TimelineService, id string) error {
	if id == "" {
		return nil
	}
	if strings.HasPrefix(id, "evt_ha_") {
		return fmt.Errorf("event ids starting with evt_ha_ are reserved for events imported from Home Assistant")
	}
	existing, err := timeSvc.GetEvent(ctx, id)
	if err != nil {
		return err
	}
	if services.SyncsWithHA(existing) {
		return fmt.Errorf("event %s syncs with Home Assistant and cannot be changed through this tool; ask the owner to change it", id)
	}
	return nil
}

type TimelineOutput struct {
	ID     string          `json:"id,omitempty"`
	Events []*domain.Event `json:"events,omitempty"`
	Status string          `json:"status"`
}

func registerTimelineTools(server *mcpsdk.Server, logger *slog.Logger, timeSvc *services.TimelineService, agentToken string) {
	mcpsdk.AddTool(server, &mcpsdk.Tool{
		Name:        "kb.manage_timeline",
		Annotations: toolAnnotations("Manage timeline events", false),
		Description: "Record and query dated events (meetings, milestones, tasks, decisions, logs, news). Actions: record_event (needs event; an event that syncs with Home Assistant, flagged with metadata.ha_calendar or imported from it, cannot be overwritten), get_timeline (optional starts_at, ends_at, limit), relate_event (needs event_id, target_id, target_kind, rel_type), unrelate_event (same fields; removes a wrong link).",
	}, timelineToolHandler(logger, timeSvc, agentToken))
}

func timelineToolHandler(logger *slog.Logger, timeSvc *services.TimelineService, agentToken string) func(context.Context, *mcpsdk.CallToolRequest, TimelineInput) (*mcpsdk.CallToolResult, TimelineOutput, error) {
	return func(ctx context.Context, req *mcpsdk.CallToolRequest, input TimelineInput) (*mcpsdk.CallToolResult, TimelineOutput, error) {
		if !authorized(ctx, input.Token, agentToken) {
			return nil, TimelineOutput{}, fmt.Errorf("unauthorized: invalid agent token")
		}

		switch input.Action {
		case "record_event":
			if input.Event == nil {
				return nil, TimelineOutput{}, fmt.Errorf("missing event data")
			}
			ev, err := input.Event.toDomain()
			if err != nil {
				return nil, TimelineOutput{}, err
			}
			if err := checkNotHASynced(ctx, timeSvc, ev.ID); err != nil {
				return nil, TimelineOutput{}, err
			}
			if err := timeSvc.RecordEvent(ctx, ev); err != nil {
				return nil, TimelineOutput{}, err
			}
			return &mcpsdk.CallToolResult{}, TimelineOutput{ID: ev.ID, Status: "event_recorded"}, nil

		case "get_timeline":
			sAt, err := parseOptionalTime("starts_at", input.StartsAt)
			if err != nil {
				return nil, TimelineOutput{}, err
			}
			eAt, err := parseOptionalTime("ends_at", input.EndsAt)
			if err != nil {
				return nil, TimelineOutput{}, err
			}
			events, err := timeSvc.FetchTimeline(ctx, sAt, eAt, input.Limit)
			if err != nil {
				return nil, TimelineOutput{}, err
			}
			return &mcpsdk.CallToolResult{}, TimelineOutput{Events: events, Status: "success"}, nil

		case "relate_event":
			if input.EventID == "" || input.TargetID == "" || input.TargetKind == "" || input.RelType == "" {
				return nil, TimelineOutput{}, fmt.Errorf("event_id, target_id, target_kind and rel_type are required")
			}
			if err := timeSvc.RelateEvent(ctx, input.EventID, input.TargetID, input.TargetKind, input.RelType); err != nil {
				return nil, TimelineOutput{}, err
			}
			return &mcpsdk.CallToolResult{}, TimelineOutput{Status: "relationship_created"}, nil

		case "unrelate_event":
			if input.EventID == "" || input.TargetID == "" || input.TargetKind == "" || input.RelType == "" {
				return nil, TimelineOutput{}, fmt.Errorf("event_id, target_id, target_kind and rel_type are required")
			}
			if err := timeSvc.UnrelateEvent(ctx, input.EventID, input.TargetID, input.TargetKind, input.RelType); err != nil {
				return nil, TimelineOutput{}, err
			}
			return &mcpsdk.CallToolResult{}, TimelineOutput{Status: "relationship_removed"}, nil

		default:
			return nil, TimelineOutput{}, fmt.Errorf("unsupported action: %s", input.Action)
		}
	}
}
