package repositories

import (
	"context"
	"time"

	"llm-wiki/apps/backend/internal/domain"
)

// ConnectorRepository persists connected accounts keyed by kind.
// Get returns (nil, nil) when the kind is not connected.
type ConnectorRepository interface {
	Get(ctx context.Context, kind string) (*domain.Connector, error)
	List(ctx context.Context) ([]*domain.Connector, error)
	// Save inserts or replaces the row for c.Kind.
	Save(ctx context.Context, c *domain.Connector) error
	// RecordCheck stores a check result (status, last error, checked time) on the row for
	// expected.Kind only if its settings (config, sealed secrets, updated_at) still equal expected's,
	// in one atomic step; it reports whether it wrote. It never touches the settings.
	RecordCheck(ctx context.Context, expected *domain.Connector, status, lastError string, checkedAt time.Time) (bool, error)
	// Delete removes the row; deleting a missing kind is not an error.
	Delete(ctx context.Context, kind string) error
}
