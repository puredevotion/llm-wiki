package mcp

import (
	"context"
	"fmt"
	"slices"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/services"
)

// WithTasks serves the project and task tools. They go through the same gate
// (grants, approvals, audit) as every other tool.
func WithTasks(projects *services.ProjectService, tasks *services.TaskService) Option {
	return func(o *options) { o.projects, o.tasks = projects, tasks }
}

// ungatedTaskOptions carries the task services into the internal, ungated
// server that runs approved calls.
func ungatedTaskOptions(o options) []Option {
	out := []Option{withInternal()}
	if o.projects != nil && o.tasks != nil {
		out = append(out, WithTasks(o.projects, o.tasks))
	}
	if o.companies != nil && o.feeds != nil {
		out = append(out, WithFeeds(o.companies, o.feeds))
	}
	if o.workspace != nil {
		out = append(out, WithWorkspace(o.workspace))
	}
	if o.whatsapp != nil {
		out = append(out, withInternalWhatsApp(o.whatsapp))
	}
	if o.signal != nil {
		out = append(out, WithSignal(o.signal))
	}
	return out
}

// Actions of kb.manage_project and kb.manage_task.
const (
	actionCreate   = "create"
	actionUpdate   = "update"
	actionGet      = "get"
	actionList     = "list"
	actionMove     = "move"
	actionComplete = "complete"
)

type ManageProjectInput struct {
	Token       string         `json:"token,omitempty" jsonschema:"optional agent api token; not needed when the request carries a Bearer header"`
	Action      string         `json:"action" jsonschema:"create, update, get or list"`
	ProjectID   string         `json:"project_id,omitempty" jsonschema:"required for update and get: ID of the project"`
	Name        string         `json:"name,omitempty" jsonschema:"required for create; new name for update"`
	Status      string         `json:"status,omitempty" jsonschema:"create and update: active (default), paused or done; list: optional status filter"`
	Description string         `json:"description,omitempty" jsonschema:"create and update: description of the project"`
	Metadata    map[string]any `json:"metadata,omitempty" jsonschema:"create and update: free-form attributes (replaces existing metadata on update)"`
	Limit       int            `json:"limit,omitempty" jsonschema:"list only: maximum projects to return, default and maximum 500"`
}

type ManageProjectOutput struct {
	Status   string            `json:"status" jsonschema:"project_created, project_updated or success"`
	Project  *domain.Project   `json:"project,omitempty" jsonschema:"the project (create, update, get)"`
	Projects []*domain.Project `json:"projects,omitempty" jsonschema:"matching projects, newest first (list)"`
}

type ManageTaskInput struct {
	Token            string   `json:"token,omitempty" jsonschema:"optional agent api token; not needed when the request carries a Bearer header"`
	Action           string   `json:"action" jsonschema:"create, update, move, complete or get"`
	TaskID           string   `json:"task_id,omitempty" jsonschema:"required for update, move, complete and get: ID of the task"`
	ID               string   `json:"id,omitempty" jsonschema:"create only: optional task ID, generated when omitted"`
	Title            string   `json:"title,omitempty" jsonschema:"required for create; new title for update"`
	Notes            string   `json:"notes,omitempty" jsonschema:"create and update: longer notes"`
	Status           string   `json:"status,omitempty" jsonschema:"create: inbox (default), next (to do), in_progress, waiting, someday or done; update and move: the status to put the task in"`
	ProjectID        string   `json:"project_id,omitempty" jsonschema:"create and update: ID of the project the task belongs to"`
	AssigneeActorID  string   `json:"assignee_actor_id,omitempty" jsonschema:"create and update: actor ID of who does the task"`
	WaitingOnActorID string   `json:"waiting_on_actor_id,omitempty" jsonschema:"create and update: actor ID the task is waiting on"`
	Context          string   `json:"context,omitempty" jsonschema:"create and update: GTD context, for example @home"`
	DueAt            string   `json:"due_at,omitempty" jsonschema:"create and update: RFC3339 due time"`
	ScheduledAt      string   `json:"scheduled_at,omitempty" jsonschema:"create and update: RFC3339 time to start"`
	HAList           string   `json:"ha_list,omitempty" jsonschema:"create and update: Home Assistant todo entity id (for example todo.house_tasks) to sync this task with both ways; flag household tasks, anything HA-related and anything about Lucy (the dog)"`
	Position         *float64 `json:"position,omitempty" jsonschema:"update and move: zero-based index inside the target status column; omit to append at the end"`
	Clear            []string `json:"clear,omitempty" jsonschema:"update only: optional fields to empty, any of notes, project_id, assignee_actor_id, waiting_on_actor_id, context, due_at, scheduled_at, ha_list"`
}

type ManageTaskOutput struct {
	Status string       `json:"status" jsonschema:"task_created, task_updated, task_moved, task_completed or success"`
	Task   *domain.Task `json:"task,omitempty" jsonschema:"the task after the change"`
}

type ListTasksInput struct {
	Token     string `json:"token,omitempty" jsonschema:"optional agent api token; not needed when the request carries a Bearer header"`
	Status    string `json:"status,omitempty" jsonschema:"optional filter: inbox, next (to do), in_progress, waiting, someday or done"`
	ProjectID string `json:"project_id,omitempty" jsonschema:"optional filter: only tasks of this project ID"`
	Assignee  string `json:"assignee,omitempty" jsonschema:"optional filter: only tasks assigned to this actor ID"`
	DueBefore string `json:"due_before,omitempty" jsonschema:"optional filter: RFC3339 time; only tasks due before it"`
	Limit     int    `json:"limit,omitempty" jsonschema:"maximum tasks to return, default and maximum 500"`
}

type ListTasksOutput struct {
	Tasks []*domain.Task `json:"tasks" jsonschema:"matching tasks ordered by column position"`
	Count int            `json:"count" jsonschema:"number of tasks returned"`
}

func registerTaskTools(server *mcpsdk.Server, o options, agentToken string) {
	if o.projects == nil || o.tasks == nil {
		return
	}
	mcpsdk.AddTool(server, &mcpsdk.Tool{
		Name:        "kb.manage_project",
		Annotations: toolAnnotations("Manage projects", false),
		Description: "Create, change and read projects that group tasks. Actions: create (needs name), update (needs project_id; any of name, status, description, metadata), get (needs project_id), list (optional status, limit). Returns the project and a status.",
	}, manageProjectHandler(o.projects, agentToken))
	mcpsdk.AddTool(server, &mcpsdk.Tool{
		Name:        "kb.manage_task",
		Annotations: toolAnnotations("Manage tasks and todos", false),
		Description: "Create and change tasks (GTD: inbox, next = to do, in_progress, waiting, someday, done). Actions: create (needs title; optional status, project_id, assignee_actor_id, waiting_on_actor_id, context, due_at, scheduled_at, notes), update (needs task_id; set fields, or name them in clear to empty them), move (needs task_id and status; optional position), complete (needs task_id), get (needs task_id). Returns the task and a status.",
	}, manageTaskHandler(o.tasks, agentToken))
	mcpsdk.AddTool(server, &mcpsdk.Tool{
		Name:        "kb.list_tasks",
		Annotations: toolAnnotations("List tasks", true),
		Description: "List tasks, optionally filtered by status, project_id, assignee (actor ID) or due_before (RFC3339). Read-only. Returns tasks ordered by their column position.",
	}, listTasksHandler(o.tasks, agentToken))
}

func manageProjectHandler(svc *services.ProjectService, agentToken string) func(context.Context, *mcpsdk.CallToolRequest, ManageProjectInput) (*mcpsdk.CallToolResult, ManageProjectOutput, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in ManageProjectInput) (*mcpsdk.CallToolResult, ManageProjectOutput, error) {
		if !authorized(ctx, in.Token, agentToken) {
			return nil, ManageProjectOutput{}, fmt.Errorf("unauthorized: invalid agent token")
		}
		switch in.Action {
		case actionCreate:
			p, err := svc.Create(ctx, services.NewProject{Name: in.Name, Status: domain.ProjectStatus(in.Status), Description: in.Description, Metadata: in.Metadata})
			return nil, ManageProjectOutput{Status: "project_created", Project: p}, err
		case actionUpdate:
			if in.ProjectID == "" {
				return nil, ManageProjectOutput{}, fmt.Errorf("project_id is required")
			}
			patch := services.ProjectPatch{Metadata: in.Metadata}
			if in.Name != "" {
				patch.Name = &in.Name
			}
			if in.Status != "" {
				st := domain.ProjectStatus(in.Status)
				patch.Status = &st
			}
			if in.Description != "" {
				patch.Description = &in.Description
			}
			p, err := svc.Update(ctx, in.ProjectID, patch)
			return nil, ManageProjectOutput{Status: "project_updated", Project: p}, err
		case actionGet:
			if in.ProjectID == "" {
				return nil, ManageProjectOutput{}, fmt.Errorf("project_id is required")
			}
			p, err := svc.Get(ctx, in.ProjectID)
			return nil, ManageProjectOutput{Status: "success", Project: p}, err
		case actionList:
			list, err := svc.List(ctx, domain.ProjectStatus(in.Status), in.Limit)
			return nil, ManageProjectOutput{Status: "success", Projects: list}, err
		default:
			return nil, ManageProjectOutput{}, fmt.Errorf("unsupported action: %s", in.Action)
		}
	}
}

var clearableTaskFields = []string{"notes", "project_id", "assignee_actor_id", "waiting_on_actor_id", "context", "due_at", "scheduled_at", "ha_list"}

func manageTaskHandler(svc *services.TaskService, agentToken string) func(context.Context, *mcpsdk.CallToolRequest, ManageTaskInput) (*mcpsdk.CallToolResult, ManageTaskOutput, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in ManageTaskInput) (*mcpsdk.CallToolResult, ManageTaskOutput, error) {
		if !authorized(ctx, in.Token, agentToken) {
			return nil, ManageTaskOutput{}, fmt.Errorf("unauthorized: invalid agent token")
		}
		needID := func() error {
			if in.TaskID == "" {
				return fmt.Errorf("task_id is required")
			}
			return nil
		}
		switch in.Action {
		case actionCreate:
			t, err := svc.Create(ctx, services.NewTask{ID: in.ID, Title: in.Title, Notes: in.Notes, Status: domain.TaskStatus(in.Status),
				ProjectID: in.ProjectID, AssigneeActorID: in.AssigneeActorID, WaitingOnActorID: in.WaitingOnActorID,
				Context: in.Context, DueAt: in.DueAt, ScheduledAt: in.ScheduledAt, HAList: in.HAList})
			return nil, ManageTaskOutput{Status: "task_created", Task: t}, err
		case actionUpdate:
			if err := needID(); err != nil {
				return nil, ManageTaskOutput{}, err
			}
			patch, err := taskPatchFrom(in)
			if err != nil {
				return nil, ManageTaskOutput{}, err
			}
			t, err := svc.Update(ctx, in.TaskID, patch)
			return nil, ManageTaskOutput{Status: "task_updated", Task: t}, err
		case actionMove:
			if err := needID(); err != nil {
				return nil, ManageTaskOutput{}, err
			}
			if in.Status == "" {
				return nil, ManageTaskOutput{}, fmt.Errorf("status is required")
			}
			var t *domain.Task
			var err error
			if in.Position == nil {
				st := domain.TaskStatus(in.Status)
				t, err = svc.Update(ctx, in.TaskID, services.TaskPatch{Status: &st})
			} else {
				t, err = svc.Move(ctx, in.TaskID, domain.TaskStatus(in.Status), *in.Position)
			}
			return nil, ManageTaskOutput{Status: "task_moved", Task: t}, err
		case actionComplete:
			if err := needID(); err != nil {
				return nil, ManageTaskOutput{}, err
			}
			done := domain.TaskDone
			t, err := svc.Update(ctx, in.TaskID, services.TaskPatch{Status: &done})
			return nil, ManageTaskOutput{Status: "task_completed", Task: t}, err
		case actionGet:
			if err := needID(); err != nil {
				return nil, ManageTaskOutput{}, err
			}
			t, err := svc.Get(ctx, in.TaskID)
			return nil, ManageTaskOutput{Status: "success", Task: t}, err
		default:
			return nil, ManageTaskOutput{}, fmt.Errorf("unsupported action: %s", in.Action)
		}
	}
}

// taskPatchFrom turns the flat MCP input into a patch: set fields change, the
// names in Clear are emptied.
func taskPatchFrom(in ManageTaskInput) (services.TaskPatch, error) {
	var p services.TaskPatch
	set := func(dst **string, v string) {
		if v != "" {
			*dst = &v
		}
	}
	set(&p.Title, in.Title)
	set(&p.Notes, in.Notes)
	set(&p.ProjectID, in.ProjectID)
	set(&p.AssigneeActorID, in.AssigneeActorID)
	set(&p.WaitingOnActorID, in.WaitingOnActorID)
	set(&p.Context, in.Context)
	set(&p.DueAt, in.DueAt)
	set(&p.ScheduledAt, in.ScheduledAt)
	set(&p.HAList, in.HAList)
	if in.Status != "" {
		st := domain.TaskStatus(in.Status)
		p.Status = &st
	}
	p.Position = in.Position
	empty := ""
	for _, f := range in.Clear {
		if !slices.Contains(clearableTaskFields, f) {
			return p, fmt.Errorf("clear: %q is not a clearable field (use one of %v)", f, clearableTaskFields)
		}
		switch f {
		case "notes":
			p.Notes = &empty
		case "project_id":
			p.ProjectID = &empty
		case "assignee_actor_id":
			p.AssigneeActorID = &empty
		case "waiting_on_actor_id":
			p.WaitingOnActorID = &empty
		case "context":
			p.Context = &empty
		case "due_at":
			p.DueAt = &empty
		case "ha_list":
			p.HAList = &empty
		case "scheduled_at":
			p.ScheduledAt = &empty
		}
	}
	return p, nil
}

func listTasksHandler(svc *services.TaskService, agentToken string) func(context.Context, *mcpsdk.CallToolRequest, ListTasksInput) (*mcpsdk.CallToolResult, ListTasksOutput, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in ListTasksInput) (*mcpsdk.CallToolResult, ListTasksOutput, error) {
		if !authorized(ctx, in.Token, agentToken) {
			return nil, ListTasksOutput{}, fmt.Errorf("unauthorized: invalid agent token")
		}
		list, err := svc.List(ctx, services.TaskQuery{Status: domain.TaskStatus(in.Status), ProjectID: in.ProjectID,
			Assignee: in.Assignee, DueBefore: in.DueBefore, Limit: in.Limit})
		if err != nil {
			return nil, ListTasksOutput{}, err
		}
		if list == nil {
			list = []*domain.Task{}
		}
		return nil, ListTasksOutput{Tasks: list, Count: len(list)}, nil
	}
}
