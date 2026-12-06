package memory

import (
	"context"
	"sort"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

type Projects struct{ *Store }
type Tasks struct{ *Store }

func (s *Store) Projects() Projects { return Projects{s} }
func (s *Store) Tasks() Tasks       { return Tasks{s} }

func cloneProject(p *domain.Project) *domain.Project {
	c := *p
	c.Metadata = make(map[string]any, len(p.Metadata))
	for k, v := range p.Metadata {
		c.Metadata[k] = v
	}
	return &c
}

func cloneTask(t *domain.Task) *domain.Task {
	c := *t
	if t.DueAt != nil {
		v := *t.DueAt
		c.DueAt = &v
	}
	if t.ScheduledAt != nil {
		v := *t.ScheduledAt
		c.ScheduledAt = &v
	}
	if t.CompletedAt != nil {
		v := *t.CompletedAt
		c.CompletedAt = &v
	}
	return &c
}

func (r Projects) Save(_ context.Context, p *domain.Project) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.projects[p.ID] = cloneProject(p)
	return nil
}

func (r Projects) FindByID(_ context.Context, id string) (*domain.Project, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok := r.projects[id]; ok {
		return cloneProject(p), nil
	}
	return nil, nil
}

func (r Projects) List(_ context.Context, status domain.ProjectStatus, limit int) ([]*domain.Project, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*domain.Project
	for _, p := range r.projects {
		if status == "" || p.Status == status {
			out = append(out, cloneProject(p))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// Save rejects a project reference that does not exist. Actor references are
// not checked: this store has no actors.
func (r Tasks) Save(_ context.Context, t *domain.Task) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t.ProjectID != "" {
		if _, ok := r.projects[t.ProjectID]; !ok {
			return domain.ErrInvalidReference
		}
	}
	r.tasks[t.ID] = cloneTask(t)
	return nil
}

func (r Tasks) FindByID(_ context.Context, id string) (*domain.Task, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t, ok := r.tasks[id]; ok {
		return cloneTask(t), nil
	}
	return nil, nil
}

func matchTask(t *domain.Task, f repositories.TaskFilter) bool {
	switch {
	case f.Status != "" && t.Status != f.Status,
		f.ProjectID != "" && t.ProjectID != f.ProjectID,
		f.AssigneeActorID != "" && t.AssigneeActorID != f.AssigneeActorID,
		f.ExcludeDone && t.Status == domain.TaskDone:
		return false
	}
	if f.DueFrom != nil && (t.DueAt == nil || t.DueAt.Before(*f.DueFrom)) {
		return false
	}
	if f.DueBefore != nil && (t.DueAt == nil || !t.DueAt.Before(*f.DueBefore)) {
		return false
	}
	return true
}

func (r Tasks) List(_ context.Context, f repositories.TaskFilter) ([]*domain.Task, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*domain.Task
	for _, t := range r.tasks {
		if matchTask(t, f) {
			out = append(out, cloneTask(t))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Position != b.Position {
			return a.Position < b.Position
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return a.ID < b.ID
	})
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

func (r Tasks) Count(_ context.Context, f repositories.TaskFilter) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, t := range r.tasks {
		if matchTask(t, f) {
			n++
		}
	}
	return n, nil
}
