package repositories

import (
	"context"

	"llm-wiki/apps/backend/internal/domain"
)

// ConnectorRepository persists connected accounts keyed by kind.
// Get returns (nil, nil) when the kind is not connected.
type ConnectorRepository interface {
	Get(ctx context.Context, kind string) (*domain.Connector, error)
	List(ctx context.Context) ([]*domain.Connector, error)
	// Save inserts or replaces the row for c.Kind.
	Save(ctx context.Context, c *domain.Connector) error
	// Delete removes the row; deleting a missing kind is not an error.
	Delete(ctx context.Context, kind string) error
}
