package services

import (
	"context"
	"fmt"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

// PendingApprovalsFunc returns the number of approvals awaiting a decision.
type PendingApprovalsFunc func(ctx context.Context) (int, error)

// OverviewCounts is the counts block of the overview. JSON is the REST
// contract.
type OverviewCounts struct {
	Inbox      int `json:"inbox"`
	Next       int `json:"next"`
	InProgress int `json:"in_progress"`
	Waiting    int `json:"waiting"`
	Someday    int `json:"someday"`
	Done       int `json:"done"`
	Projects   int `json:"projects"`
	People     int `json:"people"`
}

// Overview is the dashboard summary served at GET /api/v1/overview. Day
// boundaries are UTC: overdue means due before today, due_today means due
// within today.
type Overview struct {
	Counts           OverviewCounts `json:"counts"`
	PendingApprovals int            `json:"pending_approvals"`
	OverdueTasks     int            `json:"overdue_tasks"`
	DueToday         int            `json:"due_today"`
	InboxCount       int            `json:"inbox_count"`
}

// OverviewService assembles the overview from the task, project, actor and
// approval stores.
type OverviewService struct {
	tasks    repositories.TaskRepository
	projects repositories.ProjectRepository
	actors   repositories.ActorRepository
	pending  PendingApprovalsFunc
	opts     taskOptions
}

// NewOverviewService wires the overview. pending may be nil (no approval
// queue configured): the count is then zero.
func NewOverviewService(tasks repositories.TaskRepository, projects repositories.ProjectRepository, actors repositories.ActorRepository, pending PendingApprovalsFunc, opts ...TaskOption) *OverviewService {
	return &OverviewService{tasks: tasks, projects: projects, actors: actors, pending: pending, opts: applyTaskOptions(opts)}
}

const maxActors = 100000

func (s *OverviewService) Overview(ctx context.Context) (Overview, error) {
	var o Overview
	for status, dst := range map[domain.TaskStatus]*int{
		domain.TaskInbox: &o.Counts.Inbox, domain.TaskNext: &o.Counts.Next, domain.TaskInProgress: &o.Counts.InProgress, domain.TaskWaiting: &o.Counts.Waiting,
		domain.TaskSomeday: &o.Counts.Someday, domain.TaskDone: &o.Counts.Done,
	} {
		n, err := s.tasks.Count(ctx, repositories.TaskFilter{Status: status})
		if err != nil {
			return Overview{}, fmt.Errorf("failed to count %s tasks: %w", status, err)
		}
		*dst = n
	}
	o.InboxCount = o.Counts.Inbox

	now := s.opts.now().UTC()
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	endOfDay := startOfDay.AddDate(0, 0, 1)
	var err error
	if o.OverdueTasks, err = s.tasks.Count(ctx, repositories.TaskFilter{ExcludeDone: true, DueBefore: &startOfDay}); err != nil {
		return Overview{}, fmt.Errorf("failed to count overdue tasks: %w", err)
	}
	if o.DueToday, err = s.tasks.Count(ctx, repositories.TaskFilter{ExcludeDone: true, DueFrom: &startOfDay, DueBefore: &endOfDay}); err != nil {
		return Overview{}, fmt.Errorf("failed to count tasks due today: %w", err)
	}

	projects, err := s.projects.List(ctx, "", 0)
	if err != nil {
		return Overview{}, fmt.Errorf("failed to count projects: %w", err)
	}
	o.Counts.Projects = len(projects)

	actors, err := s.actors.List(ctx, maxActors)
	if err != nil {
		return Overview{}, fmt.Errorf("failed to count people: %w", err)
	}
	for _, a := range actors {
		if a.Kind == "person" {
			o.Counts.People++
		}
	}

	if s.pending != nil {
		if o.PendingApprovals, err = s.pending(ctx); err != nil {
			return Overview{}, fmt.Errorf("failed to count pending approvals: %w", err)
		}
	}
	return o, nil
}
