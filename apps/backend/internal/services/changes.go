package services

import (
	"context"
	"time"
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
