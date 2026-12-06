package services

import (
	"context"
	"strings"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

// ActivityService answers "who did what, when, connected to whom".
type ActivityService struct {
	query repositories.ActivityQuery
}

func NewActivityService(q repositories.ActivityQuery) *ActivityService {
	return &ActivityService{query: q}
}

// List returns activities newest first. Blank filters are unconstrained and
// the limit is clamped (default 50, maximum 500). The result is never nil.
func (s *ActivityService) List(ctx context.Context, f domain.EventFilter) ([]*domain.Activity, error) {
	f.Entity, f.ActorID = strings.TrimSpace(f.Entity), strings.TrimSpace(f.ActorID)
	f.Limit = clampLimit(f.Limit)
	out, err := s.query.Query(ctx, f)
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []*domain.Activity{}
	}
	return out, nil
}
