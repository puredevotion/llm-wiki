package repositories

import (
	"context"

	"llm-wiki/apps/backend/internal/domain"
)

// HASyncRepository persists the mapping and change snapshot of items synced with Home Assistant.
type HASyncRepository interface {
	// List returns every row of a kind (domain.HASyncTask or domain.HASyncEvent), ordered by kb id.
	List(ctx context.Context, kind string) ([]*domain.HASyncItem, error)
	// Save inserts or replaces the row for (Kind, KBID).
	Save(ctx context.Context, item *domain.HASyncItem) error
	// Delete removes the row; deleting a missing row is not an error.
	Delete(ctx context.Context, kind, kbID string) error

	// ListUnlinked returns the remembered unlinked Home Assistant items of a kind, ordered by
	// entity and uid.
	ListUnlinked(ctx context.Context, kind string) ([]*domain.HASyncUnlinked, error)
	// SaveUnlinked inserts or replaces the row for (Kind, HAEntity, HAUID).
	SaveUnlinked(ctx context.Context, u *domain.HASyncUnlinked) error
	// DeleteUnlinked removes the row; deleting a missing row is not an error.
	DeleteUnlinked(ctx context.Context, kind, haEntity, haUID string) error
}
