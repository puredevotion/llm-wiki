package services

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"strings"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

const (
	maxTitleLen = 1000
	maxListSize = 500
)

func newEntityID(prefix string) string { return prefix + "_" + randomHex(8) }

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", domain.ErrInvalidInput, fmt.Sprintf(format, args...))
}

// parseTime parses an RFC3339 value into UTC; empty means unset (nil).
func parseTime(field, v string) (*time.Time, error) {
	if v == "" {
		return nil, nil
	}
	ts, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return nil, invalid("%s must be an RFC3339 timestamp, got %q", field, v)
	}
	ts = ts.UTC()
	return &ts, nil
}

// ---- projects ---------------------------------------------------------

// ProjectService manages projects.
type ProjectService struct {
	projects repositories.ProjectRepository
	graph    repositories.GraphRepository
	opts     taskOptions
}

func NewProjectService(projects repositories.ProjectRepository, graph repositories.GraphRepository, opts ...TaskOption) *ProjectService {
	return &ProjectService{projects: projects, graph: graph, opts: applyTaskOptions(opts)}
}

// NewProject is the input of ProjectService.Create. It is also the JSON body
// of POST /api/v1/projects.
type NewProject struct {
	ID          string               `json:"id,omitempty" jsonschema:"optional; generated when omitted"`
	Name        string               `json:"name" jsonschema:"project name"`
	Status      domain.ProjectStatus `json:"status,omitempty" jsonschema:"active (default), paused or done"`
	Description string               `json:"description,omitempty" jsonschema:"optional longer description"`
	Metadata    map[string]any       `json:"metadata,omitempty" jsonschema:"optional free-form attributes"`
}

// ProjectPatch changes only the fields that are set. It is also the JSON body
// of PATCH /api/v1/projects/{id}.
type ProjectPatch struct {
	Name        *string               `json:"name,omitempty" jsonschema:"new name"`
	Status      *domain.ProjectStatus `json:"status,omitempty" jsonschema:"active, paused or done"`
	Description *string               `json:"description,omitempty" jsonschema:"new description"`
	Metadata    map[string]any        `json:"metadata,omitempty" jsonschema:"replaces the metadata when set"`
}

func (s *ProjectService) Create(ctx context.Context, in NewProject) (*domain.Project, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, invalid("name is required")
	}
	if in.Status == "" {
		in.Status = domain.ProjectActive
	}
	if !in.Status.Valid() {
		return nil, invalid("status must be one of active, paused, done")
	}
	if in.ID == "" {
		in.ID = newEntityID("proj")
	}
	if in.Metadata == nil {
		in.Metadata = map[string]any{}
	}
	if existing, err := s.projects.FindByID(ctx, in.ID); err != nil {
		return nil, fmt.Errorf("failed to check project: %w", err)
	} else if existing != nil {
		return nil, fmt.Errorf("%w: project %q", domain.ErrConflict, in.ID)
	}
	now := s.opts.now().UTC()
	p := &domain.Project{ID: in.ID, Name: name, Status: in.Status, Description: in.Description, Metadata: in.Metadata, CreatedAt: now, UpdatedAt: now}
	if err := s.saveWithEvent(ctx, p, domain.EventProjectCreated, now); err != nil {
		return nil, err
	}
	s.syncGraph(ctx, p)
	s.opts.publisher.PublishChange(ctx, ChangeEvent{Kind: "project", Op: "created", ID: p.ID, At: now})
	return p, nil
}

func (s *ProjectService) Update(ctx context.Context, id string, patch ProjectPatch) (*domain.Project, error) {
	p, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if patch.Name != nil {
		name := strings.TrimSpace(*patch.Name)
		if name == "" {
			return nil, invalid("name must not be empty")
		}
		p.Name = name
	}
	if patch.Status != nil {
		if !patch.Status.Valid() {
			return nil, invalid("status must be one of active, paused, done")
		}
		p.Status = *patch.Status
	}
	if patch.Description != nil {
		p.Description = *patch.Description
	}
	if patch.Metadata != nil {
		p.Metadata = patch.Metadata
	}
	p.UpdatedAt = s.opts.now().UTC()
	if err := s.saveWithEvent(ctx, p, domain.EventProjectUpdated, p.UpdatedAt); err != nil {
		return nil, err
	}
	s.syncGraph(ctx, p)
	s.opts.publisher.PublishChange(ctx, ChangeEvent{Kind: "project", Op: "updated", ID: p.ID, At: p.UpdatedAt})
	return p, nil
}

// saveWithEvent stores p and its domain event atomically.
func (s *ProjectService) saveWithEvent(ctx context.Context, p *domain.Project, typ string, at time.Time) error {
	return s.opts.atomically(ctx, func(ctx context.Context) error {
		if err := s.projects.Save(ctx, p); err != nil {
			return fmt.Errorf("failed to save project: %w", err)
		}
		return s.opts.emit(ctx, typ, "project", p.ID, at, map[string]any{"name": p.Name, "status": string(p.Status)})
	})
}

func (s *ProjectService) Get(ctx context.Context, id string) (*domain.Project, error) {
	p, err := s.projects.FindByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("failed to load project: %w", err)
	}
	if p == nil {
		return nil, fmt.Errorf("%w: project %q", domain.ErrNotFound, id)
	}
	return p, nil
}

func (s *ProjectService) List(ctx context.Context, status domain.ProjectStatus, limit int) ([]*domain.Project, error) {
	if status != "" && !status.Valid() {
		return nil, invalid("status must be one of active, paused, done")
	}
	list, err := s.projects.List(ctx, status, clampList(limit))
	if err != nil {
		return nil, fmt.Errorf("failed to list projects: %w", err)
	}
	return list, nil
}

// syncGraph mirrors the project into the graph, best-effort: the SQL store is
// the source of truth and a graph failure never fails the write.
func (s *ProjectService) syncGraph(ctx context.Context, p *domain.Project) {
	if s.graph == nil {
		return
	}
	if err := s.graph.UpsertNode(ctx, p.ID, "Project", map[string]any{"name": p.Name}); err != nil {
		slog.WarnContext(ctx, "graph sync of project failed", "project_id", p.ID, "error", err)
	}
}

func clampList(n int) int {
	if n <= 0 || n > maxListSize {
		return maxListSize
	}
	return n
}

// ---- tasks ------------------------------------------------------------

// haListRe matches a Home Assistant todo entity id.
var haListRe = regexp.MustCompile(`^todo\.[a-z0-9_]+$`)

// normalizeHAList trims and validates an optional todo entity id.
func normalizeHAList(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v != "" && !haListRe.MatchString(v) {
		return "", invalid("ha_list must be a Home Assistant todo entity id such as todo.house_tasks")
	}
	return v, nil
}

// TaskService manages tasks and their GTD board ordering.
type TaskService struct {
	tasks repositories.TaskRepository
	graph repositories.GraphRepository
	opts  taskOptions
}

func NewTaskService(tasks repositories.TaskRepository, graph repositories.GraphRepository, opts ...TaskOption) *TaskService {
	return &TaskService{tasks: tasks, graph: graph, opts: applyTaskOptions(opts)}
}

// NewTask is the input of TaskService.Create and the JSON body of
// POST /api/v1/tasks. Times are RFC3339.
type NewTask struct {
	ID               string            `json:"id,omitempty" jsonschema:"optional; generated when omitted"`
	Title            string            `json:"title" jsonschema:"what needs doing"`
	Notes            string            `json:"notes,omitempty" jsonschema:"optional longer notes"`
	Status           domain.TaskStatus `json:"status,omitempty" jsonschema:"inbox (default), next (to do), in_progress, waiting, someday or done"`
	ProjectID        string            `json:"project_id,omitempty" jsonschema:"optional ID of the project this task belongs to"`
	AssigneeActorID  string            `json:"assignee_actor_id,omitempty" jsonschema:"optional actor ID of who does it"`
	WaitingOnActorID string            `json:"waiting_on_actor_id,omitempty" jsonschema:"optional actor ID this task is waiting on"`
	Context          string            `json:"context,omitempty" jsonschema:"optional GTD context, for example @home"`
	DueAt            string            `json:"due_at,omitempty" jsonschema:"optional RFC3339 due time"`
	ScheduledAt      string            `json:"scheduled_at,omitempty" jsonschema:"optional RFC3339 time to start"`
	HAList           string            `json:"ha_list,omitempty" jsonschema:"optional Home Assistant todo entity id (for example todo.house_tasks); the task then syncs both ways with that list"`
}

// TaskPatch changes only the fields that are set. For optional references and
// times an empty string clears the field. Setting status without position
// appends the task to the end of the target column; setting position places
// it at that zero-based index. It is also the JSON body of
// PATCH /api/v1/tasks/{id}.
type TaskPatch struct {
	Title            *string            `json:"title,omitempty" jsonschema:"new title"`
	Notes            *string            `json:"notes,omitempty" jsonschema:"new notes"`
	Status           *domain.TaskStatus `json:"status,omitempty" jsonschema:"inbox, next (to do), in_progress, waiting, someday or done"`
	ProjectID        *string            `json:"project_id,omitempty" jsonschema:"project ID; empty string removes the task from its project"`
	AssigneeActorID  *string            `json:"assignee_actor_id,omitempty" jsonschema:"actor ID; empty string clears"`
	WaitingOnActorID *string            `json:"waiting_on_actor_id,omitempty" jsonschema:"actor ID; empty string clears"`
	Context          *string            `json:"context,omitempty" jsonschema:"GTD context; empty string clears"`
	DueAt            *string            `json:"due_at,omitempty" jsonschema:"RFC3339 due time; empty string clears"`
	ScheduledAt      *string            `json:"scheduled_at,omitempty" jsonschema:"RFC3339 start time; empty string clears"`
	Position         *float64           `json:"position,omitempty" jsonschema:"zero-based index inside the (new) status column"`
	HAList           *string            `json:"ha_list,omitempty" jsonschema:"Home Assistant todo entity id; empty string stops syncing"`
}

// TaskQuery filters TaskService.List. DueBefore is RFC3339.
type TaskQuery struct {
	Status    domain.TaskStatus
	ProjectID string
	Assignee  string
	DueBefore string
	Limit     int
}

func (s *TaskService) Create(ctx context.Context, in NewTask) (*domain.Task, error) {
	title := strings.TrimSpace(in.Title)
	switch {
	case title == "":
		return nil, invalid("title is required")
	case len(title) > maxTitleLen:
		return nil, invalid("title is longer than %d characters", maxTitleLen)
	}
	if in.Status == "" {
		in.Status = domain.TaskInbox
	}
	if !in.Status.Valid() {
		return nil, invalid("status must be one of inbox, next, in_progress, waiting, someday, done")
	}
	haList, err := normalizeHAList(in.HAList)
	if err != nil {
		return nil, err
	}
	due, err := parseTime("due_at", in.DueAt)
	if err != nil {
		return nil, err
	}
	sched, err := parseTime("scheduled_at", in.ScheduledAt)
	if err != nil {
		return nil, err
	}
	if in.ID == "" {
		in.ID = newEntityID("task")
	}
	if existing, err := s.tasks.FindByID(ctx, in.ID); err != nil {
		return nil, fmt.Errorf("failed to check task: %w", err)
	} else if existing != nil {
		return nil, fmt.Errorf("%w: task %q", domain.ErrConflict, in.ID)
	}
	now := s.opts.now().UTC()
	t := &domain.Task{ID: in.ID, Title: title, Notes: in.Notes, Status: in.Status, ProjectID: in.ProjectID,
		AssigneeActorID: in.AssigneeActorID, WaitingOnActorID: in.WaitingOnActorID, Context: in.Context,
		DueAt: due, ScheduledAt: sched, HAList: haList, CreatedAt: now, UpdatedAt: now}
	if t.Status == domain.TaskDone {
		t.CompletedAt = &now
	}
	err = s.opts.atomically(ctx, func(ctx context.Context) error {
		end, err := s.endOfColumn(ctx, t.Status)
		if err != nil {
			return err
		}
		t.Position = end
		if err := s.save(ctx, t); err != nil {
			return err
		}
		return s.opts.emit(ctx, domain.EventTaskCreated, "task", t.ID, now, taskPayload(t, ""))
	})
	if err != nil {
		return nil, err
	}
	s.syncGraph(ctx, nil, t)
	s.opts.publisher.PublishChange(ctx, ChangeEvent{Kind: "task", Op: "created", ID: t.ID, At: now})
	return t, nil
}

func (s *TaskService) Get(ctx context.Context, id string) (*domain.Task, error) {
	t, err := s.tasks.FindByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("failed to load task: %w", err)
	}
	if t == nil {
		return nil, fmt.Errorf("%w: task %q", domain.ErrNotFound, id)
	}
	return t, nil
}

func (s *TaskService) List(ctx context.Context, q TaskQuery) ([]*domain.Task, error) {
	if q.Status != "" && !q.Status.Valid() {
		return nil, invalid("status must be one of inbox, next, in_progress, waiting, someday, done")
	}
	before, err := parseTime("due_before", q.DueBefore)
	if err != nil {
		return nil, err
	}
	list, err := s.tasks.List(ctx, repositories.TaskFilter{Status: q.Status, ProjectID: q.ProjectID,
		AssigneeActorID: q.Assignee, DueBefore: before, Limit: clampList(q.Limit)})
	if err != nil {
		return nil, fmt.Errorf("failed to list tasks: %w", err)
	}
	return list, nil
}

// Update applies a partial change. A status change or an explicit position
// also reorders the board columns (see place).
func (s *TaskService) Update(ctx context.Context, id string, patch TaskPatch) (*domain.Task, error) {
	t, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	prev := *t
	if patch.Title != nil {
		title := strings.TrimSpace(*patch.Title)
		switch {
		case title == "":
			return nil, invalid("title must not be empty")
		case len(title) > maxTitleLen:
			return nil, invalid("title is longer than %d characters", maxTitleLen)
		}
		t.Title = title
	}
	if patch.Notes != nil {
		t.Notes = *patch.Notes
	}
	if patch.Context != nil {
		t.Context = *patch.Context
	}
	if patch.ProjectID != nil {
		t.ProjectID = *patch.ProjectID
	}
	if patch.AssigneeActorID != nil {
		t.AssigneeActorID = *patch.AssigneeActorID
	}
	if patch.WaitingOnActorID != nil {
		t.WaitingOnActorID = *patch.WaitingOnActorID
	}
	if patch.DueAt != nil {
		if t.DueAt, err = parseTime("due_at", *patch.DueAt); err != nil {
			return nil, err
		}
	}
	if patch.ScheduledAt != nil {
		if t.ScheduledAt, err = parseTime("scheduled_at", *patch.ScheduledAt); err != nil {
			return nil, err
		}
	}
	if patch.HAList != nil {
		if t.HAList, err = normalizeHAList(*patch.HAList); err != nil {
			return nil, err
		}
	}
	status := t.Status
	if patch.Status != nil {
		status = *patch.Status
		if !status.Valid() {
			return nil, invalid("status must be one of inbox, next, in_progress, waiting, someday, done")
		}
	}
	if patch.Position != nil && math.IsNaN(*patch.Position) {
		return nil, invalid("position must be a number")
	}
	t.UpdatedAt = s.opts.now().UTC()
	op := "updated"
	if status != prev.Status {
		op = "moved"
	}
	err = s.opts.atomically(ctx, func(ctx context.Context) error {
		if status != prev.Status || patch.Position != nil {
			pos, appendToEnd := 0.0, patch.Position == nil
			if !appendToEnd {
				pos = *patch.Position
			}
			if err := s.place(ctx, t, status, pos, appendToEnd); err != nil {
				return err
			}
		} else if err := s.save(ctx, t); err != nil {
			return err
		}
		return s.emitChange(ctx, &prev, t)
	})
	if err != nil {
		return nil, err
	}
	s.syncGraph(ctx, &prev, t)
	s.opts.publisher.PublishChange(ctx, ChangeEvent{Kind: "task", Op: op, ID: t.ID, At: t.UpdatedAt})
	return t, nil
}

// Move puts a task into a status column at a zero-based index (clamped to the
// column, fractions floored), renumbering the affected columns to 0..n-1.
func (s *TaskService) Move(ctx context.Context, id string, status domain.TaskStatus, position float64) (*domain.Task, error) {
	if !status.Valid() {
		return nil, invalid("status must be one of inbox, next, in_progress, waiting, someday, done")
	}
	if math.IsNaN(position) {
		return nil, invalid("position must be a number")
	}
	t, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	prev := *t
	t.UpdatedAt = s.opts.now().UTC()
	err = s.opts.atomically(ctx, func(ctx context.Context) error {
		if err := s.place(ctx, t, status, position, false); err != nil {
			return err
		}
		return s.emitChange(ctx, &prev, t)
	})
	if err != nil {
		return nil, err
	}
	s.syncGraph(ctx, &prev, t)
	s.opts.publisher.PublishChange(ctx, ChangeEvent{Kind: "task", Op: "moved", ID: t.ID, At: t.UpdatedAt})
	return t, nil
}

// taskPayload is the payload of every task event: enough to name the task,
// its project and its status without reading the task back.
func taskPayload(t *domain.Task, fromStatus string) map[string]any {
	m := map[string]any{"title": t.Title, "status": string(t.Status)}
	if t.ProjectID != "" {
		m["project_id"] = t.ProjectID
	}
	if fromStatus != "" {
		m["from_status"] = fromStatus
	}
	return m
}

// emitChange publishes task.completed when the task just became done,
// task.moved when its status changed, else task.updated.
func (s *TaskService) emitChange(ctx context.Context, prev, t *domain.Task) error {
	typ := domain.EventTaskUpdated
	switch {
	case t.Status == domain.TaskDone && prev.Status != domain.TaskDone:
		typ = domain.EventTaskCompleted
	case t.Status != prev.Status:
		typ = domain.EventTaskMoved
	}
	from := ""
	if t.Status != prev.Status {
		from = string(prev.Status)
	}
	return s.opts.emit(ctx, typ, "task", t.ID, t.UpdatedAt, taskPayload(t, from))
}

// place saves t (whose other fields are already updated) into column status
// at index pos (or the end), maintaining completed_at and the dense 0..n-1
// ordering of the destination column and, on a status change, the source
// column.
func (s *TaskService) place(ctx context.Context, t *domain.Task, status domain.TaskStatus, pos float64, toEnd bool) error {
	from := t.Status
	switch {
	case status == domain.TaskDone && from != domain.TaskDone:
		at := s.opts.now().UTC()
		t.CompletedAt = &at
	case status != domain.TaskDone:
		t.CompletedAt = nil
	}
	t.Status = status

	col, err := s.tasks.List(ctx, repositories.TaskFilter{Status: status})
	if err != nil {
		return fmt.Errorf("failed to load column %s: %w", status, err)
	}
	others := make([]*domain.Task, 0, len(col))
	for _, c := range col {
		if c.ID != t.ID {
			others = append(others, c)
		}
	}
	idx := len(others)
	if !toEnd {
		idx = int(math.Max(0, math.Min(math.Floor(pos), float64(len(others)))))
	}
	ordered := make([]*domain.Task, 0, len(others)+1)
	ordered = append(ordered, others[:idx]...)
	ordered = append(ordered, t)
	ordered = append(ordered, others[idx:]...)
	if err := s.renumber(ctx, ordered, t); err != nil {
		return err
	}
	if from == status {
		return nil
	}
	rest, err := s.tasks.List(ctx, repositories.TaskFilter{Status: from})
	if err != nil {
		return fmt.Errorf("failed to load column %s: %w", from, err)
	}
	return s.renumber(ctx, rest, nil)
}

// renumber gives list positions 0..n-1 and saves every task that changed (and
// always primary, which carries the caller's other edits).
func (s *TaskService) renumber(ctx context.Context, list []*domain.Task, primary *domain.Task) error {
	for i, c := range list {
		pos := float64(i)
		if c != primary && c.Position == pos {
			continue
		}
		c.Position = pos
		if err := s.save(ctx, c); err != nil {
			return err
		}
	}
	return nil
}

func (s *TaskService) endOfColumn(ctx context.Context, status domain.TaskStatus) (float64, error) {
	col, err := s.tasks.List(ctx, repositories.TaskFilter{Status: status})
	if err != nil {
		return 0, fmt.Errorf("failed to load column %s: %w", status, err)
	}
	if len(col) == 0 {
		return 0, nil
	}
	return col[len(col)-1].Position + 1, nil
}

// save persists t, turning a dangling reference into invalid input.
func (s *TaskService) save(ctx context.Context, t *domain.Task) error {
	if err := s.tasks.Save(ctx, t); err != nil {
		if errors.Is(err, domain.ErrInvalidReference) {
			return fmt.Errorf("%w: %v", domain.ErrInvalidInput, err)
		}
		return fmt.Errorf("failed to save task: %w", err)
	}
	return nil
}

// syncGraph mirrors the task and its edges into the graph, best-effort: the
// SQL store is the source of truth and a graph failure never fails the write.
// Edges are created only when the reference is new or changed (the graph port
// has no edge delete, so an edge to a previous project or actor is left in
// place).
func (s *TaskService) syncGraph(ctx context.Context, prev, t *domain.Task) {
	if s.graph == nil {
		return
	}
	warn := func(what string, err error) {
		slog.WarnContext(ctx, "graph sync of task failed", "task_id", t.ID, "step", what, "error", err)
	}
	if err := s.graph.UpsertNode(ctx, t.ID, "Task", map[string]any{"title": t.Title, "status": string(t.Status)}); err != nil {
		warn("node", err)
		return
	}
	link := func(oldID, newID, toLabel, rel string) {
		if newID == "" || newID == oldID {
			return
		}
		if err := s.graph.CreateRelationship(ctx, t.ID, "Task", newID, toLabel, rel); err != nil {
			warn(rel, err)
		}
	}
	var oldProject, oldAssignee, oldWaiting string
	if prev != nil {
		oldProject, oldAssignee, oldWaiting = prev.ProjectID, prev.AssigneeActorID, prev.WaitingOnActorID
	}
	link(oldProject, t.ProjectID, "Project", "IN_PROJECT")
	// Actors are Person nodes in the graph.
	link(oldAssignee, t.AssigneeActorID, "Person", "ASSIGNED_TO")
	link(oldWaiting, t.WaitingOnActorID, "Person", "WAITING_ON")
}
