package repositories

import (
	"context"

	"llm-wiki/apps/backend/internal/domain"
)

// UpsertOutcome says what an upsert did to the stored row.
type UpsertOutcome string

const (
	UpsertCreated   UpsertOutcome = "created"
	UpsertUpdated   UpsertOutcome = "updated"
	UpsertUnchanged UpsertOutcome = "unchanged"
)

// CompanyFilter narrows CompanyRepository.List. Zero fields are ignored.
type CompanyFilter struct {
	// Query matches the display name or an alias (case-insensitive substring)
	// or the normalised name (substring of the normalised query).
	Query string
	// ParentID lists the direct subsidiaries of that company.
	ParentID string
	// Limit of zero or less means no limit.
	Limit int
}

// CompanyRepository persists company profiles. Lookups return (nil, nil)
// when nothing matches. Called with a transaction ctx (Transactor.WithTx) the
// adapter joins the transaction.
type CompanyRepository interface {
	// Upsert stores c keyed by its NormalizedName (required). A new company is
	// inserted as given (ID and timestamps from c). An existing one is merged
	// with domain.MergeCompany and written only when that changed something,
	// with UpdatedAt taken from c. A ParentID that does not exist fails with
	// domain.ErrInvalidReference. It returns the stored profile afterwards.
	Upsert(ctx context.Context, c *domain.Company) (*domain.Company, UpsertOutcome, error)
	FindByID(ctx context.Context, id string) (*domain.Company, error)
	FindByNormalizedName(ctx context.Context, normalized string) (*domain.Company, error)
	// List returns companies ordered by name (case-insensitive), then id.
	List(ctx context.Context, f CompanyFilter) ([]*domain.Company, error)
}

// EventLinkRepository links timeline events to companies (with a role) and
// to projects. Links are upserts keyed by (event, entity); a missing event
// or entity fails with domain.ErrInvalidReference.
type EventLinkRepository interface {
	LinkCompany(ctx context.Context, l domain.EventLink) error
	LinkProject(ctx context.Context, l domain.EventLink) error
	// LinkActor links an event to an actor (a person it involves); idempotent.
	LinkActor(ctx context.Context, l domain.EventLink) error
	// UnlinkProject and UnlinkActor remove one link; a missing link is not an error.
	UnlinkProject(ctx context.Context, eventID, projectID string) error
	UnlinkActor(ctx context.Context, eventID, actorID string) error
	// CompanyEvents and ProjectEvents return links newest first (OccurredAt
	// descending, then event id). A limit of zero or less means no limit.
	CompanyEvents(ctx context.Context, companyID string, limit int) ([]domain.EventLink, error)
	ProjectEvents(ctx context.Context, projectID string, limit int) ([]domain.EventLink, error)
	ActorEvents(ctx context.Context, actorID string, limit int) ([]domain.EventLink, error)
}
