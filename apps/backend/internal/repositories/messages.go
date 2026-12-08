package repositories

import (
	"context"

	"llm-wiki/apps/backend/internal/domain"
)

// MessageRepository keeps recent WhatsApp and Signal messages.
type MessageRepository interface {
	// Save inserts messages, or updates the text of one already stored under the same channel
	// and external id (an edit), and then deletes the oldest messages beyond keep (zero or
	// less keeps all), in one transaction. It returns how many messages were new.
	Save(ctx context.Context, msgs []*domain.Message, keep int) (int, error)
	// Query returns messages newest first, or oldest first with filter.Oldest.
	Query(ctx context.Context, f domain.MessageFilter) ([]*domain.Message, error)
	// Delete removes the messages the filter selects and returns how many. The filter must
	// name a channel, chat or sender, or nothing is deleted and an error is returned.
	Delete(ctx context.Context, f domain.MessageFilter) (int, error)
	// Count returns how many messages are stored.
	Count(ctx context.Context) (int, error)
}
