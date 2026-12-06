package rest

import (
	"context"
	"errors"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

var errStoreDown = errors.New("store down")

type brokenTasks struct{}

func (*brokenTasks) Save(context.Context, *domain.Task) error               { return errStoreDown }
func (*brokenTasks) FindByID(context.Context, string) (*domain.Task, error) { return nil, errStoreDown }
func (*brokenTasks) Count(context.Context, repositories.TaskFilter) (int, error) {
	return 0, errStoreDown
}
func (*brokenTasks) List(context.Context, repositories.TaskFilter) ([]*domain.Task, error) {
	return nil, errStoreDown
}

type brokenProjects struct{}

func (brokenProjects) Save(context.Context, *domain.Project) error { return errStoreDown }
func (brokenProjects) FindByID(context.Context, string) (*domain.Project, error) {
	return nil, errStoreDown
}
func (brokenProjects) List(context.Context, domain.ProjectStatus, int) ([]*domain.Project, error) {
	return nil, errStoreDown
}
