package memory

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

// Companies is the in-memory CompanyRepository.
type Companies struct{ *Store }

// EventLinks is the in-memory EventLinkRepository.
type EventLinks struct{ *Store }

// Timeline is the in-memory TimelineRepository.
type Timeline struct{ *Store }

func (s *Store) Companies() Companies   { return Companies{s} }
func (s *Store) EventLinks() EventLinks { return EventLinks{s} }
func (s *Store) Timeline() Timeline     { return Timeline{s} }

type linkKey struct{ event, entity string }

func (r Companies) byNormalized(n string) *domain.Company {
	for _, c := range r.companies {
		if c.NormalizedName == n {
			return c
		}
	}
	return nil
}

func (r Companies) Upsert(_ context.Context, in *domain.Company) (*domain.Company, repositories.UpsertOutcome, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	checkParent := func(id string) error {
		if id == "" {
			return nil
		}
		if _, ok := r.companies[id]; !ok {
			return fmt.Errorf("%w: parent company %q", domain.ErrInvalidReference, id)
		}
		return nil
	}
	stored := r.byNormalized(in.NormalizedName)
	if stored == nil {
		if err := checkParent(in.ParentID); err != nil {
			return nil, "", err
		}
		c := domain.CloneCompany(in)
		r.companies[c.ID] = c
		return domain.CloneCompany(c), repositories.UpsertCreated, nil
	}
	merged, changed := domain.MergeCompany(stored, in)
	if !changed {
		return domain.CloneCompany(stored), repositories.UpsertUnchanged, nil
	}
	if merged.ParentID != stored.ParentID {
		if err := checkParent(merged.ParentID); err != nil {
			return nil, "", err
		}
	}
	merged.UpdatedAt = in.UpdatedAt
	r.companies[merged.ID] = merged
	return domain.CloneCompany(merged), repositories.UpsertUpdated, nil
}

func (r Companies) FindByID(_ context.Context, id string) (*domain.Company, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.companies[id]; ok {
		return domain.CloneCompany(c), nil
	}
	return nil, nil
}

func (r Companies) FindByNormalizedName(_ context.Context, n string) (*domain.Company, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c := r.byNormalized(n); c != nil {
		return domain.CloneCompany(c), nil
	}
	return nil, nil
}

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

func matchCompany(c *domain.Company, f repositories.CompanyFilter) bool {
	if f.ParentID != "" && c.ParentID != f.ParentID {
		return false
	}
	q := strings.TrimSpace(f.Query)
	if q == "" {
		return true
	}
	if containsFold(c.Name, q) {
		return true
	}
	for _, a := range c.Aliases {
		if containsFold(a, q) {
			return true
		}
	}
	n := domain.NormalizeCompanyName(q)
	return n != "" && strings.Contains(c.NormalizedName, n)
}

func (r Companies) List(_ context.Context, f repositories.CompanyFilter) ([]*domain.Company, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*domain.Company
	for _, c := range r.companies {
		if matchCompany(c, f) {
			out = append(out, domain.CloneCompany(c))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if a != b {
			return a < b
		}
		return out[i].ID < out[j].ID
	})
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

func (r EventLinks) link(kind string, l domain.EventLink) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.timeline[l.EventID]; !ok {
		return fmt.Errorf("%w: event %q", domain.ErrInvalidReference, l.EventID)
	}
	links := r.companyLinks
	_, ok := r.companies[l.EntityID]
	switch kind {
	case "project":
		links = r.projectLinks
		_, ok = r.projects[l.EntityID]
		l.Role = ""
	case "actor":
		// The memory store keeps no actor table, so any actor id is accepted.
		links = r.actorLinks
		ok = l.EntityID != ""
		l.Role = ""
	}
	if !ok {
		return fmt.Errorf("%w: %s %q", domain.ErrInvalidReference, kind, l.EntityID)
	}
	links[linkKey{l.EventID, l.EntityID}] = l
	return nil
}

func (r EventLinks) LinkCompany(_ context.Context, l domain.EventLink) error {
	return r.link("company", l)
}
func (r EventLinks) LinkProject(_ context.Context, l domain.EventLink) error {
	return r.link("project", l)
}

func (r EventLinks) linksOf(kind string) map[linkKey]domain.EventLink {
	switch kind {
	case "project":
		return r.projectLinks
	case "actor":
		return r.actorLinks
	}
	return r.companyLinks
}

func (r EventLinks) LinkActor(_ context.Context, l domain.EventLink) error {
	return r.link("actor", l)
}

func (r EventLinks) ActorEvents(_ context.Context, actorID string, limit int) ([]domain.EventLink, error) {
	return r.list("actor", actorID, limit), nil
}

func (r EventLinks) unlink(kind, eventID, entityID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.linksOf(kind), linkKey{eventID, entityID})
	return nil
}

func (r EventLinks) UnlinkProject(_ context.Context, eventID, projectID string) error {
	return r.unlink("project", eventID, projectID)
}

func (r EventLinks) UnlinkActor(_ context.Context, eventID, actorID string) error {
	return r.unlink("actor", eventID, actorID)
}

func (r EventLinks) list(kind, entityID string, limit int) []domain.EventLink {
	r.mu.Lock()
	defer r.mu.Unlock()
	links := r.linksOf(kind)
	out := []domain.EventLink{}
	for k, l := range links {
		if k.entity == entityID {
			out = append(out, l)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].OccurredAt.Equal(out[j].OccurredAt) {
			return out[i].OccurredAt.After(out[j].OccurredAt)
		}
		return out[i].EventID > out[j].EventID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (r EventLinks) CompanyEvents(_ context.Context, companyID string, limit int) ([]domain.EventLink, error) {
	return r.list("company", companyID, limit), nil
}

func (r EventLinks) ProjectEvents(_ context.Context, projectID string, limit int) ([]domain.EventLink, error) {
	return r.list("project", projectID, limit), nil
}

func cloneTimelineEvent(e *domain.Event) *domain.Event {
	c := *e
	c.Metadata = make(map[string]any, len(e.Metadata))
	for k, v := range e.Metadata {
		c.Metadata[k] = v
	}
	return &c
}

func eventTime(e *domain.Event) time.Time {
	if e.OccurredAt != nil {
		return *e.OccurredAt
	}
	if e.StartsAt != nil {
		return *e.StartsAt
	}
	return time.Time{}
}

func (r Timeline) Save(_ context.Context, e *domain.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.timeline[e.ID] = cloneTimelineEvent(e)
	return nil
}

func (r Timeline) FindByID(_ context.Context, id string) (*domain.Event, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.timeline[id]; ok {
		return cloneTimelineEvent(e), nil
	}
	return nil, nil
}

// Fetch mirrors the SQL adapter: events whose time is within [from, to],
// newest first.
func (r Timeline) Fetch(_ context.Context, from, to *time.Time, limit int) ([]*domain.Event, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*domain.Event
	for _, e := range r.timeline {
		at := eventTime(e)
		if (from != nil && at.Before(*from)) || (to != nil && at.After(*to)) {
			continue
		}
		out = append(out, cloneTimelineEvent(e))
	}
	sort.Slice(out, func(i, j int) bool { return eventTime(out[i]).After(eventTime(out[j])) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
