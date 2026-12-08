package memory

import (
	"context"
	"fmt"
	"sort"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

type eventRow struct {
	event       domain.DomainEvent
	publishedAt *time.Time
	attempts    int
	lastError   string
}

type memTxKey struct{}

// Events is the in-memory EventOutbox.
type Events struct{ *Store }

func (s *Store) Events() Events { return Events{s} }

// WithTx runs fn and restores the previous state of the store when it fails.
// It serialises transactions; unlike a database it does not isolate
// concurrent plain writes, which is acceptable for tests and ephemeral runs.
func (s *Store) WithTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if _, nested := ctx.Value(memTxKey{}).(bool); nested {
		return fn(ctx)
	}
	ctx = context.WithValue(ctx, memTxKey{}, true)
	s.txMu.Lock()
	defer s.txMu.Unlock()
	s.mu.Lock()
	agents := make(map[string]*domain.Agent, len(s.agents))
	for k, v := range s.agents {
		agents[k] = cloneAgent(v)
	}
	approvals := make(map[string]*domain.Approval, len(s.approvals))
	for k, v := range s.approvals {
		approvals[k] = cloneApproval(v)
	}
	audit := append([]*domain.AuditEntry(nil), s.audit...)
	projects := make(map[string]*domain.Project, len(s.projects))
	for k, v := range s.projects {
		projects[k] = cloneProject(v)
	}
	tasks := make(map[string]*domain.Task, len(s.tasks))
	for k, v := range s.tasks {
		tasks[k] = cloneTask(v)
	}
	companies := make(map[string]*domain.Company, len(s.companies))
	for k, v := range s.companies {
		companies[k] = domain.CloneCompany(v)
	}
	timeline := make(map[string]*domain.Event, len(s.timeline))
	for k, v := range s.timeline {
		timeline[k] = cloneTimelineEvent(v)
	}
	companyLinks, projectLinks, actorLinks := copyLinks(s.companyLinks), copyLinks(s.projectLinks), copyLinks(s.actorLinks)
	events := append([]*eventRow(nil), s.events...)
	rows := make([]eventRow, len(events))
	for i, e := range events {
		rows[i] = *e
	}
	s.mu.Unlock()
	if err := fn(ctx); err != nil {
		s.mu.Lock()
		s.agents, s.approvals, s.audit = agents, approvals, audit
		s.projects, s.tasks = projects, tasks
		s.companies, s.timeline, s.companyLinks, s.projectLinks, s.actorLinks = companies, timeline, companyLinks, projectLinks, actorLinks
		s.events = events
		for i, e := range events {
			*e = rows[i]
		}
		s.mu.Unlock()
		return err
	}
	return nil
}

func copyLinks(in map[linkKey]domain.EventLink) map[linkKey]domain.EventLink {
	out := make(map[linkKey]domain.EventLink, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (r Events) Publish(_ context.Context, e *domain.DomainEvent) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, x := range r.events {
		if x.event.ID == e.ID {
			return fmt.Errorf("event %s already exists", e.ID)
		}
	}
	c := *e
	c.Payload = append([]byte(nil), e.Payload...)
	r.events = append(r.events, &eventRow{event: c})
	return nil
}

func (r Events) find(id string) *eventRow {
	for _, x := range r.events {
		if x.event.ID == id {
			return x
		}
	}
	return nil
}

func cloneEvent(e domain.DomainEvent) *domain.DomainEvent {
	e.Payload = append([]byte(nil), e.Payload...)
	return &e
}

func (r Events) Pending(_ context.Context, limit, maxAttempts int) ([]*domain.DomainEvent, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*domain.DomainEvent
	for _, x := range r.events {
		if x.publishedAt == nil && x.attempts < maxAttempts {
			out = append(out, cloneEvent(x.event))
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].OccurredAt.Before(out[j].OccurredAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (r Events) MarkPublished(_ context.Context, id string, at time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if x := r.find(id); x != nil {
		x.publishedAt, x.lastError = &at, ""
	}
	return nil
}

func (r Events) MarkFailed(_ context.Context, id, errText string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if x := r.find(id); x != nil {
		x.attempts++
		x.lastError = errText
	}
	return nil
}

func (r Events) Get(_ context.Context, id string) (*repositories.OutboxRow, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	x := r.find(id)
	if x == nil {
		return nil, nil
	}
	row := &repositories.OutboxRow{Event: cloneEvent(x.event), Attempts: x.attempts, LastError: x.lastError}
	if x.publishedAt != nil {
		t := *x.publishedAt
		row.PublishedAt = &t
	}
	return row, nil
}

func (r Events) Query(_ context.Context, f domain.EventFilter) ([]*domain.Activity, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	keys := map[string]bool{}
	for _, k := range f.ActionKeys {
		keys[k] = true
	}
	var matched []*domain.DomainEvent
	for i := len(r.events) - 1; i >= 0; i-- {
		e := &r.events[i].event
		switch {
		case f.ActorID != "" && e.ActorID != f.ActorID:
			continue
		case f.Entity != "" && e.SubjectID != f.Entity && e.ActorID != f.Entity && !keys[e.RequestID] && !keys[e.ID]:
			continue
		case f.From != nil && e.OccurredAt.Before(*f.From):
			continue
		case f.To != nil && e.OccurredAt.After(*f.To):
			continue
		}
		matched = append(matched, cloneEvent(*e))
	}
	sort.SliceStable(matched, func(i, j int) bool { return matched[i].OccurredAt.After(matched[j].OccurredAt) })
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if len(matched) > limit {
		matched = matched[:limit]
	}
	out := make([]*domain.Activity, 0, len(matched))
	for _, e := range matched {
		out = append(out, &domain.Activity{
			ID: e.ID, Type: e.Type, ActorID: e.ActorID, SubjectKind: e.SubjectKind, SubjectID: e.SubjectID,
			OccurredAt: e.OccurredAt, RequestID: e.RequestID, Summary: e.Summary(""), Related: []domain.RelatedEntity{},
		})
	}
	return out, nil
}
