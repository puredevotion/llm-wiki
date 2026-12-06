package repositories

import (
	"context"
	"time"

	"llm-wiki/apps/backend/internal/domain"
)

// Transactor runs fn atomically. Repositories called with the ctx passed to
// fn join the transaction; an error from fn rolls every write back.
type Transactor interface {
	WithTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// EventPublisher appends a domain event to the outbox. Called with a
// transaction ctx it commits or rolls back with the surrounding state change.
type EventPublisher interface {
	Publish(ctx context.Context, e *domain.DomainEvent) error
}

// EventOutbox is the projector's view of the outbox plus the activity read
// side.
type EventOutbox interface {
	EventPublisher
	// Pending returns unpublished events with fewer than maxAttempts failed
	// attempts, oldest first.
	Pending(ctx context.Context, limit, maxAttempts int) ([]*domain.DomainEvent, error)
	MarkPublished(ctx context.Context, id string, at time.Time) error
	// MarkFailed increments attempts and stores the error text.
	MarkFailed(ctx context.Context, id, errText string) error
	// Query lists events (published or not) newest first. Actor names are
	// filled when the adapter knows them.
	Query(ctx context.Context, f domain.EventFilter) ([]*domain.Activity, error)
	// Get returns one event with its delivery counters; nil when unknown.
	Get(ctx context.Context, id string) (*OutboxRow, error)
}

// OutboxRow is a stored event plus delivery bookkeeping.
type OutboxRow struct {
	Event       *domain.DomainEvent
	PublishedAt *time.Time
	Attempts    int
	LastError   string
}

// ActivityGraph is the graph side of the activity query (Cypher lives in the
// adapter).
type ActivityGraph interface {
	// ActionKeys returns the request or event keys of Action nodes that act
	// on the entity or on a node directly connected to it.
	ActionKeys(ctx context.Context, entityID string, limit int) ([]string, error)
	// Related returns, per action key, the entities the action acted on.
	Related(ctx context.Context, keys []string) (map[string][]domain.RelatedEntity, error)
}

// ActivityQuery answers "who did what when, connected to X".
type ActivityQuery interface {
	Query(ctx context.Context, f domain.EventFilter) ([]*domain.Activity, error)
}
