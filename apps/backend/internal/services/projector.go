package services

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

// Projector turns outbox domain events into the two read models that answer
// "who did what, when, connected to whom":
//
//   - the timeline (an events row per domain event, via TimelineService), and
//   - the graph (Actor, Action and Approval nodes with PERFORMED, ON,
//     REQUESTED_APPROVAL, DECIDED, EXECUTED_AS and CREATED edges).
//
// Projection is at-least-once and idempotent: node writes are upserts, edges
// are MERGEd, and the timeline entry id derives from the event id, so
// re-running an event (crash before it was marked published) changes
// nothing. A failing event is retried on later polls until maxAttempts and
// never blocks the events behind it.
type Projector struct {
	outbox   repositories.EventOutbox
	timeline *TimelineService
	graph    repositories.GraphRepository
	lookup   AgentLookup
	actors   repositories.ActorRepository
	logger   *slog.Logger

	interval    time.Duration
	batch       int
	maxAttempts int
	now         func() time.Time
}

// Projector defaults.
const (
	DefaultProjectorInterval    = 2 * time.Second
	DefaultProjectorBatch       = 100
	DefaultProjectorMaxAttempts = 10
)

// NewProjector builds a projector. lookup resolves actor ids to names and
// kinds; it may be nil.
func NewProjector(outbox repositories.EventOutbox, timeline *TimelineService, graph repositories.GraphRepository, lookup AgentLookup, logger *slog.Logger) *Projector {
	if logger == nil {
		logger = slog.Default()
	}
	return &Projector{outbox: outbox, timeline: timeline, graph: graph, lookup: lookup, logger: logger,
		interval: DefaultProjectorInterval, batch: DefaultProjectorBatch, maxAttempts: DefaultProjectorMaxAttempts, now: time.Now}
}

// WithActors makes the projector save the actor row of every agent it
// references (idempotent), so timeline entries never point at a missing
// actor, including for agents created before actor links existed.
func (p *Projector) WithActors(actors repositories.ActorRepository) *Projector {
	p.actors = actors
	return p
}

// WithInterval sets the poll interval (non-positive keeps the default).
func (p *Projector) WithInterval(d time.Duration) *Projector {
	if d > 0 {
		p.interval = d
	}
	return p
}

// Run polls until ctx is cancelled and then returns. It drains the backlog
// without waiting while batches come back full, and logs one metrics line
// per productive or failing batch.
func (p *Projector) Run(ctx context.Context) {
	p.logger.Info("projector started", "interval", p.interval.String(), "batch", p.batch, "max_attempts", p.maxAttempts)
	defer p.logger.Info("projector stopped")
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		for {
			start := p.now()
			n, failed := p.RunOnce(ctx)
			if n+failed > 0 {
				p.logger.Info("projector batch", "projected", n, "failed", failed, "duration_ms", p.now().Sub(start).Milliseconds())
			}
			if n+failed < p.batch || ctx.Err() != nil {
				break
			}
		}
		timer.Reset(p.interval)
	}
}

// RunOnce projects one batch of pending events and returns how many were
// projected and how many failed (and were left for retry).
func (p *Projector) RunOnce(ctx context.Context) (projected, failed int) {
	if ctx.Err() != nil {
		return 0, 0
	}
	events, err := p.outbox.Pending(ctx, p.batch, p.maxAttempts)
	if err != nil {
		p.logger.Error("projector: read outbox", "error", err)
		return 0, 0
	}
	for _, e := range events {
		if ctx.Err() != nil {
			return projected, failed
		}
		if err := p.Project(ctx, e); err != nil {
			failed++
			p.logger.Warn("projector: event failed", "event_id", e.ID, "type", e.Type, "error", err)
			if merr := p.outbox.MarkFailed(ctx, e.ID, err.Error()); merr != nil {
				p.logger.Error("projector: record failure", "event_id", e.ID, "error", merr)
			}
			continue
		}
		if err := p.outbox.MarkPublished(ctx, e.ID, p.now().UTC()); err != nil {
			// The event is projected; it will be re-projected (idempotently).
			failed++
			p.logger.Error("projector: mark published", "event_id", e.ID, "error", err)
			continue
		}
		projected++
	}
	return projected, failed
}

func actionID(key string) string { return "act_" + key }

// actionKey is the stable key of the Action a request or event produced: the
// request id when there is one (so the tool call, its approval and what it
// ingested share a node), else the event id.
func actionKey(e *domain.DomainEvent) string {
	if e.RequestID != "" {
		return e.RequestID
	}
	return e.ID
}

// Project writes one event to the timeline and the graph. It is safe to call
// repeatedly for the same event.
func (p *Projector) Project(ctx context.Context, e *domain.DomainEvent) error {
	name, err := p.ensureActor(ctx, e.ActorID)
	if err != nil {
		return err
	}
	if err := p.recordTimeline(ctx, e, name); err != nil {
		return err
	}
	return p.projectGraph(ctx, e)
}

// actorInfo resolves an actor id to a display name and kind. Unknown ids
// (including "system") fall back to the id itself.
func (p *Projector) actorInfo(ctx context.Context, id string) (name, kind string, agent *domain.Agent, err error) {
	if id == "" {
		return "", "", nil, nil
	}
	if id == SystemDecider {
		return id, "system", nil, nil
	}
	if p.lookup != nil {
		if agent, err = p.lookup(ctx, id); err != nil {
			return "", "", nil, fmt.Errorf("resolve actor %s: %w", id, err)
		}
	}
	if agent == nil {
		return id, "unknown", nil, nil
	}
	kind = "agent"
	if agent.IsHuman() {
		kind = "person"
	}
	return agent.Name, kind, agent, nil
}

// ensureActor upserts the actor's graph node (and actor row when configured)
// and returns its display name.
func (p *Projector) ensureActor(ctx context.Context, id string) (string, error) {
	if id == "" {
		return "", nil
	}
	name, kind, agent, err := p.actorInfo(ctx, id)
	if err != nil {
		return "", err
	}
	if agent != nil && p.actors != nil {
		if err := p.actors.Save(ctx, actorFor(agent)); err != nil {
			return "", fmt.Errorf("save actor %s: %w", id, err)
		}
	}
	if err := p.graph.UpsertNode(ctx, id, "Actor", map[string]any{"name": name, "kind": kind}); err != nil {
		return "", err
	}
	return name, nil
}

// auditDerived reports whether an event type comes straight from audit,
// approval or agent-management rows (ADR 0004 keeps those behind
// admin.audit:read). They are projected to the graph for the admin-only
// activity query but not to the general timeline.
func auditDerived(typ string) bool {
	switch typ {
	case domain.EventAgentToolCalled, domain.EventApprovalRequested, domain.EventApprovalDecided,
		domain.EventApprovalExecuted, domain.EventAgentCreated, domain.EventAgentRevoked:
		return true
	}
	return false
}

// graphOnly reports event types that are projected to the graph but not the
// timeline: company profile changes (one per company, so a large feed import
// would flood the timeline). The import itself reaches the timeline once as
// feed.imported; the news items already are timeline events (kind news).
func graphOnly(typ string) bool {
	return typ == domain.EventCompanyCreated || typ == domain.EventCompanyUpdated
}

func (p *Projector) recordTimeline(ctx context.Context, e *domain.DomainEvent, actorName string) error {
	if auditDerived(e.Type) {
		return nil // admin.audit:read-grade facts never enter the public timeline
	}
	if graphOnly(e.Type) {
		return nil
	}
	id := "evt_" + e.ID
	recordedAt := p.now().UTC()
	existing, err := p.timeline.GetEvent(ctx, id)
	if err != nil {
		return err
	}
	if existing != nil {
		// Events are immutable, but a previous attempt may have written only
		// the SQL row. Re-run RecordEvent (every step is an upsert keyed by
		// the event id) so the graph node and sync operation get completed.
		recordedAt = existing.RecordedAt
	}
	at := e.OccurredAt
	meta := map[string]any{"domain_event_id": e.ID, "type": e.Type}
	if e.RequestID != "" {
		meta["request_id"] = e.RequestID
	}
	for _, k := range []string{"capability", "decision", "result", "tool"} {
		if v := e.PayloadString(k); v != "" {
			meta[k] = v
		}
	}
	createdBy := ""
	if _, _, agent, _ := p.actorInfo(ctx, e.ActorID); agent != nil {
		createdBy = e.ActorID
	}
	return p.timeline.RecordEvent(ctx, &domain.Event{
		ID: id, Kind: domain.EventLog, Title: e.Summary(actorName), OccurredAt: &at,
		RecordedAt: recordedAt, CreatedBy: createdBy, Metadata: meta,
	})
}

func (p *Projector) action(ctx context.Context, key, title, typ string, at time.Time) (string, error) {
	id := actionID(key)
	err := p.graph.UpsertNode(ctx, id, "Action", map[string]any{"title": title, "type": typ, "occurred_at": at.UTC().Format(time.RFC3339)})
	return id, err
}

func (p *Projector) edge(ctx context.Context, from, fromLabel, to, toLabel, rel string) error {
	return p.graph.CreateRelationship(ctx, from, fromLabel, to, toLabel, rel)
}

func (p *Projector) approval(ctx context.Context, id, tool, status string) error {
	props := map[string]any{}
	if tool != "" {
		props["tool"] = tool
	}
	if status != "" {
		props["status"] = status
	}
	return p.graph.UpsertNode(ctx, id, "Approval", props)
}

func (p *Projector) projectGraph(ctx context.Context, e *domain.DomainEvent) error {
	switch e.Type {
	case domain.EventAgentToolCalled:
		act, err := p.action(ctx, actionKey(e), e.PayloadString("tool"), e.Type, e.OccurredAt)
		if err != nil {
			return err
		}
		return p.performed(ctx, e.ActorID, act)

	case domain.EventApprovalRequested:
		act, err := p.action(ctx, actionKey(e), e.PayloadString("tool"), e.Type, e.OccurredAt)
		if err != nil {
			return err
		}
		if err := p.approval(ctx, e.SubjectID, e.PayloadString("tool"), "pending"); err != nil {
			return err
		}
		if err := p.performed(ctx, e.ActorID, act); err != nil {
			return err
		}
		return p.edge(ctx, act, "Action", e.SubjectID, "Approval", "REQUESTED_APPROVAL")

	case domain.EventApprovalDecided:
		if err := p.approval(ctx, e.SubjectID, e.PayloadString("tool"), e.PayloadString("decision")); err != nil {
			return err
		}
		if e.ActorID == "" {
			return nil
		}
		return p.edge(ctx, e.ActorID, "Actor", e.SubjectID, "Approval", "DECIDED")

	case domain.EventApprovalExecuted:
		if err := p.approval(ctx, e.SubjectID, e.PayloadString("tool"), "executed"); err != nil {
			return err
		}
		act, err := p.action(ctx, "exec_"+e.SubjectID, e.PayloadString("tool"), e.Type, e.OccurredAt)
		if err != nil {
			return err
		}
		if err := p.edge(ctx, e.SubjectID, "Approval", act, "Action", "EXECUTED_AS"); err != nil {
			return err
		}
		return p.performed(ctx, e.PayloadString("agent_id"), act)

	case domain.EventAgentCreated:
		name := e.PayloadString("name")
		if name == "" {
			name = e.SubjectID
		}
		kind := "agent"
		if e.PayloadString("kind") == string(domain.AgentHuman) {
			kind = "person"
		}
		if err := p.graph.UpsertNode(ctx, e.SubjectID, "Actor", map[string]any{"name": name, "kind": kind}); err != nil {
			return err
		}
		if e.ActorID == "" {
			return nil
		}
		return p.edge(ctx, e.ActorID, "Actor", e.SubjectID, "Actor", "CREATED")

	case domain.EventAgentRevoked:
		if _, err := p.ensureActor(ctx, e.SubjectID); err != nil {
			return err
		}
		act, err := p.action(ctx, e.ID, "revoke agent", e.Type, e.OccurredAt)
		if err != nil {
			return err
		}
		if err := p.performed(ctx, e.ActorID, act); err != nil {
			return err
		}
		return p.edge(ctx, act, "Action", e.SubjectID, "Actor", "ON")

	case domain.EventKnowledgeIngested:
		act, err := p.action(ctx, actionKey(e), "ingest "+e.PayloadString("title"), e.Type, e.OccurredAt)
		if err != nil {
			return err
		}
		if err := p.performed(ctx, e.ActorID, act); err != nil {
			return err
		}
		if err := p.edge(ctx, act, "Action", e.SubjectID, "Zettel", "ON"); err != nil {
			return err
		}
		if id := e.PayloadString("source_id"); id != "" {
			if err := p.edge(ctx, act, "Action", id, "Source", "ON"); err != nil {
				return err
			}
		}
		if id := e.PayloadString("project_id"); id != "" {
			if err := p.edge(ctx, act, "Action", id, "Project", "ON"); err != nil {
				return err
			}
		}
		for _, id := range e.PayloadStrings("topic_ids") {
			if err := p.edge(ctx, act, "Action", id, "Topic", "ON"); err != nil {
				return err
			}
		}

	case domain.EventTaskCreated, domain.EventTaskUpdated, domain.EventTaskMoved, domain.EventTaskCompleted:
		return p.projectTask(ctx, e)

	case domain.EventProjectCreated, domain.EventProjectUpdated:
		act, err := p.action(ctx, actionKey(e), e.Summary(""), e.Type, e.OccurredAt)
		if err != nil {
			return err
		}
		if err := p.performed(ctx, e.ActorID, act); err != nil {
			return err
		}
		if err := p.ensureProjectNode(ctx, e.SubjectID, e.PayloadString("name")); err != nil {
			return err
		}
		return p.edge(ctx, act, "Action", e.SubjectID, "Project", "ON")

	case domain.EventFeedImported:
		act, err := p.action(ctx, actionKey(e), e.Summary(""), e.Type, e.OccurredAt)
		if err != nil {
			return err
		}
		if err := p.performed(ctx, e.ActorID, act); err != nil {
			return err
		}
		if err := p.ensureProjectNode(ctx, e.SubjectID, e.PayloadString("feed")); err != nil {
			return err
		}
		return p.edge(ctx, act, "Action", e.SubjectID, "Project", "ON")

	case domain.EventCompanyCreated, domain.EventCompanyUpdated:
		act, err := p.action(ctx, actionKey(e), e.Summary(""), e.Type, e.OccurredAt)
		if err != nil {
			return err
		}
		if err := p.performed(ctx, e.ActorID, act); err != nil {
			return err
		}
		props := map[string]any{}
		if n := e.PayloadString("name"); n != "" {
			props["name"] = n
		}
		if err := p.graph.UpsertNode(ctx, e.SubjectID, "Company", props); err != nil {
			return err
		}
		return p.edge(ctx, act, "Action", e.SubjectID, "Company", "ON")
	}
	// Other (future) event types only reach the timeline until they get a
	// graph mapping here.
	return nil
}

// performed links an actor to an action, making sure the actor node exists.
func (p *Projector) performed(ctx context.Context, actorID, action string) error {
	if actorID == "" {
		return nil
	}
	if _, err := p.ensureActor(ctx, actorID); err != nil {
		return err
	}
	return p.edge(ctx, actorID, "Actor", action, "Action", "PERFORMED")
}

// ensureProjectNode makes sure the Project node exists (the tasks service
// mirrors it too, best-effort) so the ON edge never dangles.
func (p *Projector) ensureProjectNode(ctx context.Context, id, name string) error {
	props := map[string]any{}
	if name != "" {
		props["name"] = name
	}
	return p.graph.UpsertNode(ctx, id, "Project", props)
}

// projectTask projects task.* events: Actor -PERFORMED-> Action -ON-> Task,
// and Action -ON-> Project when the task belongs to one, so the activity of
// a project includes its tasks'.
func (p *Projector) projectTask(ctx context.Context, e *domain.DomainEvent) error {
	act, err := p.action(ctx, actionKey(e), e.Summary(""), e.Type, e.OccurredAt)
	if err != nil {
		return err
	}
	if err := p.performed(ctx, e.ActorID, act); err != nil {
		return err
	}
	props := map[string]any{"title": e.PayloadString("title")}
	if st := e.PayloadString("status"); st != "" {
		props["status"] = st
	}
	if err := p.graph.UpsertNode(ctx, e.SubjectID, "Task", props); err != nil {
		return err
	}
	if err := p.edge(ctx, act, "Action", e.SubjectID, "Task", "ON"); err != nil {
		return err
	}
	if pid := e.PayloadString("project_id"); pid != "" {
		if err := p.ensureProjectNode(ctx, pid, ""); err != nil {
			return err
		}
		return p.edge(ctx, act, "Action", pid, "Project", "ON")
	}
	return nil
}
