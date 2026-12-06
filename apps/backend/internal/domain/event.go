package domain

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Domain event types. The set is open: later task.* and project.* types are
// added the same way (a constant plus a projector case).
const (
	EventAgentToolCalled   = "agent.tool_called"
	EventApprovalRequested = "approval.requested"
	EventApprovalDecided   = "approval.decided"
	EventApprovalExecuted  = "approval.executed"
	EventAgentCreated      = "agent.created"
	EventAgentRevoked      = "agent.revoked"
	EventKnowledgeIngested = "knowledge.ingested"
	EventTaskCreated       = "task.created"
	EventTaskUpdated       = "task.updated"
	EventTaskMoved         = "task.moved"
	EventTaskCompleted     = "task.completed"
	EventProjectCreated    = "project.created"
	EventProjectUpdated    = "project.updated"
	EventCompanyCreated    = "company.created"
	EventCompanyUpdated    = "company.updated"
	EventFeedImported      = "feed.imported"
)

// DomainEvent is an immutable fact ("who did what, when, to what") written to
// the outbox in the same transaction as the state change it describes. The
// projector turns it into timeline entries and graph nodes and edges.
type DomainEvent struct {
	ID          string          `json:"id"`
	Type        string          `json:"type"`
	ActorID     string          `json:"actor_id"`
	SubjectID   string          `json:"subject_id"`
	SubjectKind string          `json:"subject_kind"`
	OccurredAt  time.Time       `json:"occurred_at"`
	RequestID   string          `json:"request_id,omitempty"`
	Payload     json.RawMessage `json:"payload,omitempty"`
}

// PayloadString reads one top-level string field of the payload.
func (e *DomainEvent) PayloadString(key string) string {
	var m map[string]any
	if json.Unmarshal(e.Payload, &m) != nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

// PayloadStrings reads one top-level string-array field of the payload.
func (e *DomainEvent) PayloadStrings(key string) []string {
	var m map[string]json.RawMessage
	if json.Unmarshal(e.Payload, &m) != nil {
		return nil
	}
	var out []string
	if json.Unmarshal(m[key], &out) != nil {
		return nil
	}
	return out
}

// PayloadInt reads one top-level numeric field of the payload (0 when absent).
func (e *DomainEvent) PayloadInt(key string) int {
	var m map[string]any
	if json.Unmarshal(e.Payload, &m) != nil {
		return 0
	}
	f, _ := m[key].(float64)
	return int(f)
}

// Summary is a one-line human readable description of the event.
func (e *DomainEvent) Summary(actorName string) string {
	if actorName == "" {
		actorName = e.ActorID
	}
	switch e.Type {
	case EventAgentToolCalled:
		return fmt.Sprintf("%s called %s (%s, %s)", actorName, e.PayloadString("tool"), e.PayloadString("decision"), e.PayloadString("result"))
	case EventApprovalRequested:
		return fmt.Sprintf("%s requested approval to call %s", actorName, e.PayloadString("tool"))
	case EventApprovalDecided:
		return fmt.Sprintf("%s %s the request to call %s", actorName, e.PayloadString("decision"), e.PayloadString("tool"))
	case EventApprovalExecuted:
		return fmt.Sprintf("approved call to %s ran: %s", e.PayloadString("tool"), e.PayloadString("result"))
	case EventAgentCreated:
		return fmt.Sprintf("%s created agent %s", actorName, e.PayloadString("name"))
	case EventAgentRevoked:
		return fmt.Sprintf("%s revoked agent %s", actorName, e.SubjectID)
	case EventKnowledgeIngested:
		return fmt.Sprintf("%s ingested %s", actorName, e.PayloadString("title"))
	case EventTaskCreated:
		return fmt.Sprintf("%s created task %q", actorName, e.PayloadString("title"))
	case EventTaskUpdated:
		return fmt.Sprintf("%s updated task %q", actorName, e.PayloadString("title"))
	case EventTaskMoved:
		return fmt.Sprintf("%s moved task %q from %s to %s", actorName, e.PayloadString("title"), e.PayloadString("from_status"), e.PayloadString("status"))
	case EventTaskCompleted:
		return fmt.Sprintf("%s completed task %q", actorName, e.PayloadString("title"))
	case EventProjectCreated:
		return fmt.Sprintf("%s created project %q", actorName, e.PayloadString("name"))
	case EventProjectUpdated:
		return fmt.Sprintf("%s updated project %q", actorName, e.PayloadString("name"))
	case EventCompanyCreated:
		return fmt.Sprintf("%s created company %q", actorName, e.PayloadString("name"))
	case EventCompanyUpdated:
		return fmt.Sprintf("%s updated company %q", actorName, e.PayloadString("name"))
	case EventFeedImported:
		return fmt.Sprintf("%s imported feed %q (%d new, %d updated events)", actorName, e.PayloadString("feed"),
			e.PayloadInt("created_events"), e.PayloadInt("updated_events"))
	}
	return strings.TrimSpace(actorName + " " + e.Type)
}

// RelatedEntity is a graph node connected to an activity.
type RelatedEntity struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Activity is one answer to "who did what, when, connected to whom".
type Activity struct {
	ID          string          `json:"id"`
	Type        string          `json:"type"`
	ActorID     string          `json:"actor_id"`
	ActorName   string          `json:"actor_name"`
	SubjectKind string          `json:"subject_kind"`
	SubjectID   string          `json:"subject_id"`
	OccurredAt  time.Time       `json:"occurred_at"`
	RequestID   string          `json:"request_id"`
	Summary     string          `json:"summary"`
	Related     []RelatedEntity `json:"related"`
}

// EventFilter selects domain events. Zero fields are unconstrained. When
// Entity is set an event matches if it is about the entity, was performed by
// it, or its request or event id is in ActionKeys (the graph's answer to
// "connected to").
type EventFilter struct {
	Entity     string
	ActorID    string
	From, To   *time.Time
	ActionKeys []string
	Limit      int
}
