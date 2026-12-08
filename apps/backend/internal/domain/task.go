package domain

import (
	"errors"
	"time"
)

// ProjectStatus is the lifecycle state of a project.
type ProjectStatus string

const (
	ProjectActive ProjectStatus = "active"
	ProjectPaused ProjectStatus = "paused"
	ProjectDone   ProjectStatus = "done"
)

// Valid reports whether s is a known project status.
func (s ProjectStatus) Valid() bool {
	return s == ProjectActive || s == ProjectPaused || s == ProjectDone
}

// TaskStatus is the GTD column a task sits in.
type TaskStatus string

const (
	TaskInbox   TaskStatus = "inbox"
	TaskNext    TaskStatus = "next" // shown as "To do"
	TaskWaiting TaskStatus = "waiting"
	TaskSomeday TaskStatus = "someday"
	TaskDone    TaskStatus = "done"
	// TaskInProgress is work that has been started. It is an open status like next.
	TaskInProgress TaskStatus = "in_progress"
)

// TaskStatuses lists every status in board order.
func TaskStatuses() []TaskStatus {
	return []TaskStatus{TaskInbox, TaskNext, TaskInProgress, TaskWaiting, TaskSomeday, TaskDone}
}

// Valid reports whether s is a known task status.
func (s TaskStatus) Valid() bool {
	for _, v := range TaskStatuses() {
		if s == v {
			return true
		}
	}
	return false
}

// Errors shared by the project and task services and adapters.
var (
	ErrInvalidInput     = errors.New("invalid input")
	ErrNotFound         = errors.New("not found")
	ErrConflict         = errors.New("already exists")
	ErrInvalidReference = errors.New("referenced project or actor does not exist")
)

// Project groups tasks. The JSON shape is the public REST contract.
type Project struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Status      ProjectStatus  `json:"status"`
	Description string         `json:"description"`
	Metadata    map[string]any `json:"metadata"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

// Task is a GTD work item. Optional references are empty strings and optional
// times are nil when unset. Position orders tasks inside one status column
// (ascending). The JSON shape is the public REST contract.
type Task struct {
	ID               string     `json:"id"`
	Title            string     `json:"title"`
	Notes            string     `json:"notes"`
	Status           TaskStatus `json:"status"`
	ProjectID        string     `json:"project_id,omitempty"`
	AssigneeActorID  string     `json:"assignee_actor_id,omitempty"`
	WaitingOnActorID string     `json:"waiting_on_actor_id,omitempty"`
	Context          string     `json:"context,omitempty"`
	DueAt            *time.Time `json:"due_at,omitempty"`
	ScheduledAt      *time.Time `json:"scheduled_at,omitempty"`
	CompletedAt      *time.Time `json:"completed_at,omitempty"`
	Position         float64    `json:"position"`
	// HAList is the Home Assistant todo entity this task syncs with (for example
	// todo.house_tasks); empty means the task is not synced.
	HAList    string    `json:"ha_list,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}
