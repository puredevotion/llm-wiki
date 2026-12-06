package services

import (
	"context"
	"encoding/json"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

// ChangeEvent describes one committed change to a project or task. It is the
// payload of the single hook point for domain-event publishing.
type ChangeEvent struct {
	Kind string // "task" or "project"
	Op   string // "created", "updated" or "moved"
	ID   string
	At   time.Time
}

// ChangePublisher is THE hook point where task and project change events are
// published. The domain-event outbox plugs in here: implement this interface
// and pass it with WithChangePublisher. It is called after the change is
// stored, must not block for long and cannot fail the write (publishing is
// best-effort from the services' point of view; the outbox owns durability).
type ChangePublisher interface {
	PublishChange(ctx context.Context, e ChangeEvent)
}

// NoopChangePublisher is the default: changes are not published anywhere.
type NoopChangePublisher struct{}

func (NoopChangePublisher) PublishChange(context.Context, ChangeEvent) {}

// TaskOption customises NewProjectService, NewTaskService and
// NewOverviewService.
type TaskOption func(*taskOptions)

type taskOptions struct {
	publisher ChangePublisher
	now       func() time.Time
	tx        repositories.Transactor
	events    repositories.EventPublisher
}

// WithDomainEvents makes project and task writes publish domain events
// (task.created, task.updated, task.moved, task.completed, project.created,
// project.updated) to the outbox in the same transaction as the write. The
// actor and request come from the CallInfo on ctx (MCP gate and REST guard
// attach it); without it the event has no actor. When the event cannot be
// written the whole write rolls back.
func WithDomainEvents(tx repositories.Transactor, pub repositories.EventPublisher) TaskOption {
	return func(o *taskOptions) { o.tx, o.events = tx, pub }
}

// atomically runs fn in one transaction when domain events are enabled.
func (o taskOptions) atomically(ctx context.Context, fn func(ctx context.Context) error) error {
	if o.tx == nil || o.events == nil {
		return fn(ctx)
	}
	return o.tx.WithTx(ctx, fn)
}

// emit appends one domain event for subjectKind/subjectID to the outbox.
func (o taskOptions) emit(ctx context.Context, typ, subjectKind, subjectID string, at time.Time, payload map[string]any) error {
	if o.events == nil {
		return nil
	}
	call, _ := CallFrom(ctx)
	b, _ := json.Marshal(payload)
	return o.events.Publish(ctx, &domain.DomainEvent{
		ID: randomHex(8), Type: typ, ActorID: call.AgentID, SubjectID: subjectID, SubjectKind: subjectKind,
		OccurredAt: at.UTC(), RequestID: call.RequestID, Payload: b,
	})
}

// WithChangePublisher installs the change-event hook (default: no-op).
func WithChangePublisher(p ChangePublisher) TaskOption {
	return func(o *taskOptions) {
		if p != nil {
			o.publisher = p
		}
	}
}

// withClock replaces the clock (tests).
func withClock(now func() time.Time) TaskOption {
	return func(o *taskOptions) { o.now = now }
}

func applyTaskOptions(opts []TaskOption) taskOptions {
	o := taskOptions{publisher: NoopChangePublisher{}, now: time.Now}
	for _, f := range opts {
		f(&o)
	}
	return o
}
