package services

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

const (
	defaultCompanyList   = 100
	defaultCompanyEvents = 50
)

// CompanyService manages company profiles (news actors). Writes publish
// company.created / company.updated to the outbox in the same transaction
// when WithDomainEvents is given; the graph mirror is best-effort.
type CompanyService struct {
	companies repositories.CompanyRepository
	links     repositories.EventLinkRepository
	timeline  repositories.TimelineRepository
	graph     repositories.GraphRepository
	opts      taskOptions
}

func NewCompanyService(companies repositories.CompanyRepository, links repositories.EventLinkRepository,
	timeline repositories.TimelineRepository, graph repositories.GraphRepository, opts ...TaskOption) *CompanyService {
	return &CompanyService{companies: companies, links: links, timeline: timeline, graph: graph, opts: applyTaskOptions(opts)}
}

// CompanyInput is the caller-facing shape of a company upsert. Parent names
// the parent company (a bare profile is created when unknown); ParentID refers
// to an existing profile instead.
type CompanyInput struct {
	Name        string         `json:"name" jsonschema:"company name as written; legal suffixes and case do not create duplicates"`
	Country     string         `json:"country,omitempty" jsonschema:"optional country"`
	Sector      string         `json:"sector,omitempty" jsonschema:"optional sector or industry"`
	Website     string         `json:"website,omitempty" jsonschema:"optional http(s) URL"`
	Description string         `json:"description,omitempty" jsonschema:"optional short description"`
	Aliases     []string       `json:"aliases,omitempty" jsonschema:"optional other spellings"`
	Parent      string         `json:"parent,omitempty" jsonschema:"optional parent company name"`
	ParentID    string         `json:"parent_id,omitempty" jsonschema:"optional parent company ID"`
	Metadata    map[string]any `json:"metadata,omitempty" jsonschema:"optional free-form attributes (merged)"`
}

// CompanyChange is one profile an upsert touched.
type CompanyChange struct {
	ID      string                     `json:"id"`
	Name    string                     `json:"name"`
	Outcome repositories.UpsertOutcome `json:"outcome"`
}

// CompanyProfile is a company with its parent, direct subsidiaries and
// related timeline events (newest first).
type CompanyProfile struct {
	Company      *domain.Company   `json:"company"`
	Parent       *domain.Company   `json:"parent"`
	Subsidiaries []*domain.Company `json:"subsidiaries"`
	Events       []*domain.Event   `json:"events"`
}

// Upsert creates or merges a profile (see domain.MergeCompany). It returns the
// stored company and every profile touched: the parent first when Parent
// named one, then the company itself.
func (s *CompanyService) Upsert(ctx context.Context, in CompanyInput) (*domain.Company, []CompanyChange, error) {
	c := &domain.Company{Name: strings.TrimSpace(in.Name), Country: strings.TrimSpace(in.Country), Sector: strings.TrimSpace(in.Sector),
		Website: strings.TrimSpace(in.Website), Description: strings.TrimSpace(in.Description), Aliases: in.Aliases,
		ParentID: strings.TrimSpace(in.ParentID), Metadata: in.Metadata}
	if err := c.Validate(); err != nil {
		return nil, nil, err
	}
	parentName := strings.TrimSpace(in.Parent)
	if len(parentName) > domain.MaxCompanyNameLen {
		return nil, nil, invalid("parent name is longer than %d characters", domain.MaxCompanyNameLen)
	}
	c.NormalizedName = domain.NormalizeCompanyName(c.Name)
	c.ID = domain.CompanyID(c.NormalizedName)
	var changes []CompanyChange
	if parentName != "" && c.ParentID == "" {
		if pn := domain.NormalizeCompanyName(parentName); pn != "" && pn != c.NormalizedName {
			parent, pc, err := s.Upsert(ctx, CompanyInput{Name: parentName})
			if err != nil {
				return nil, nil, fmt.Errorf("parent %q: %w", parentName, err)
			}
			changes = append(changes, pc...)
			c.ParentID = parent.ID
		}
	}
	if c.ParentID == c.ID {
		c.ParentID = ""
	}
	if c.Metadata == nil {
		c.Metadata = map[string]any{}
	}
	now := s.opts.now().UTC()
	c.CreatedAt, c.UpdatedAt = now, now
	var (
		stored  *domain.Company
		outcome repositories.UpsertOutcome
	)
	err := s.opts.atomically(ctx, func(ctx context.Context) error {
		var err error
		if stored, outcome, err = s.companies.Upsert(ctx, c); err != nil {
			return fmt.Errorf("failed to save company: %w", err)
		}
		typ := domain.EventCompanyUpdated
		switch outcome {
		case repositories.UpsertUnchanged:
			return nil
		case repositories.UpsertCreated:
			typ = domain.EventCompanyCreated
		}
		return s.opts.emit(ctx, typ, "company", stored.ID, now, map[string]any{"name": stored.Name, "country": stored.Country, "sector": stored.Sector})
	})
	if err != nil {
		return nil, nil, err
	}
	s.syncGraph(ctx, stored)
	return stored, append(changes, CompanyChange{ID: stored.ID, Name: stored.Name, Outcome: outcome}), nil
}

// syncGraph mirrors the profile, best-effort: SQL is the source of truth.
func (s *CompanyService) syncGraph(ctx context.Context, c *domain.Company) {
	if s.graph == nil {
		return
	}
	if err := s.graph.UpsertNode(ctx, c.ID, "Company", map[string]any{"name": c.Name, "country": c.Country, "sector": c.Sector}); err != nil {
		slog.WarnContext(ctx, "graph sync of company failed", "company_id", c.ID, "error", err)
		return
	}
	if c.ParentID != "" {
		if err := s.graph.CreateRelationship(ctx, c.ID, "Company", c.ParentID, "Company", "SUBSIDIARY_OF"); err != nil {
			slog.WarnContext(ctx, "graph sync of company parent failed", "company_id", c.ID, "error", err)
		}
	}
}

// find resolves an id or a name (any spelling).
func (s *CompanyService) find(ctx context.Context, idOrName string) (*domain.Company, error) {
	key := strings.TrimSpace(idOrName)
	if key == "" {
		return nil, invalid("company id or name is required")
	}
	c, err := s.companies.FindByID(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("failed to load company: %w", err)
	}
	if c == nil {
		if n := domain.NormalizeCompanyName(key); n != "" {
			if c, err = s.companies.FindByNormalizedName(ctx, n); err != nil {
				return nil, fmt.Errorf("failed to load company: %w", err)
			}
		}
	}
	if c == nil {
		return nil, fmt.Errorf("%w: company %q", domain.ErrNotFound, key)
	}
	return c, nil
}

// Get returns the profile with parent, subsidiaries and up to eventLimit
// related events newest first (default 50).
func (s *CompanyService) Get(ctx context.Context, idOrName string, eventLimit int) (*CompanyProfile, error) {
	c, err := s.find(ctx, idOrName)
	if err != nil {
		return nil, err
	}
	prof := &CompanyProfile{Company: c, Subsidiaries: []*domain.Company{}, Events: []*domain.Event{}}
	if c.ParentID != "" {
		if prof.Parent, err = s.companies.FindByID(ctx, c.ParentID); err != nil {
			return nil, fmt.Errorf("failed to load parent: %w", err)
		}
	}
	subs, err := s.companies.List(ctx, repositories.CompanyFilter{ParentID: c.ID, Limit: maxListSize})
	if err != nil {
		return nil, fmt.Errorf("failed to list subsidiaries: %w", err)
	}
	if subs != nil {
		prof.Subsidiaries = subs
	}
	if eventLimit <= 0 || eventLimit > maxListSize {
		eventLimit = defaultCompanyEvents
	}
	if prof.Events, err = loadLinkedEvents(ctx, s.timeline, func() ([]domain.EventLink, error) {
		return s.links.CompanyEvents(ctx, c.ID, eventLimit)
	}); err != nil {
		return nil, err
	}
	return prof, nil
}

// loadLinkedEvents resolves links to events in link order, skipping links
// whose event is gone.
func loadLinkedEvents(ctx context.Context, timeline repositories.TimelineRepository, list func() ([]domain.EventLink, error)) ([]*domain.Event, error) {
	links, err := list()
	if err != nil {
		return nil, fmt.Errorf("failed to list event links: %w", err)
	}
	out := []*domain.Event{}
	for _, l := range links {
		e, err := timeline.FindByID(ctx, l.EventID)
		if err != nil {
			return nil, fmt.Errorf("failed to load event: %w", err)
		}
		if e != nil {
			out = append(out, e)
		}
	}
	return out, nil
}

// List returns profiles by name; q matches name, aliases or normalised name.
func (s *CompanyService) List(ctx context.Context, q string, limit int) ([]*domain.Company, error) {
	if limit <= 0 {
		limit = defaultCompanyList
	}
	list, err := s.companies.List(ctx, repositories.CompanyFilter{Query: q, Limit: clampList(limit)})
	if err != nil {
		return nil, fmt.Errorf("failed to list companies: %w", err)
	}
	if list == nil {
		list = []*domain.Company{}
	}
	return list, nil
}

// isNotFound reports a domain not-found error.
func isNotFound(err error) bool { return errors.Is(err, domain.ErrNotFound) }
