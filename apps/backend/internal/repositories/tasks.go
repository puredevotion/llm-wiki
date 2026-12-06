package repositories

import (
	"context"
	"time"

	"llm-wiki/apps/backend/internal/domain"
)

// ProjectRepository persists projects. Lookups return (nil, nil) when
// nothing matches.
type ProjectRepository interface {
	// Save upserts the project.
	Save(ctx context.Context, project *domain.Project) error
	FindByID(ctx context.Context, id string) (*domain.Project, error)
	// List returns projects newest first; an empty status means all. A limit
	// of zero or less means no limit.
	List(ctx context.Context, status domain.ProjectStatus, limit int) ([]*domain.Project, error)
}

// TaskFilter narrows List and Count. Zero fields are ignored.
type TaskFilter struct {
	Status          domain.TaskStatus
	ProjectID       string
	AssigneeActorID string
	// DueFrom and DueBefore bound due_at: DueFrom <= due_at < DueBefore.
	// Tasks without a due date never match a due bound.
	DueFrom     *time.Time
	DueBefore   *time.Time
	ExcludeDone bool
	// Limit of zero or less means no limit.
	Limit int
}

// TaskRepository persists tasks. A reference to a project or actor that does
// not exist makes Save fail with domain.ErrInvalidReference.
type TaskRepository interface {
	// Save upserts the task.
	Save(ctx context.Context, task *domain.Task) error
	FindByID(ctx context.Context, id string) (*domain.Task, error)
	// List returns tasks by position ascending, then creation time, then id,
	// so one status column comes back in board order.
	List(ctx context.Context, filter TaskFilter) ([]*domain.Task, error)
	Count(ctx context.Context, filter TaskFilter) (int, error)
}
