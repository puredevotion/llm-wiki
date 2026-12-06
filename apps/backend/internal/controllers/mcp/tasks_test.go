package mcp

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"llm-wiki/apps/backend/internal/config"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/services"
	"llm-wiki/apps/backend/internal/storage/memory"
)

type tasksEnv struct {
	url   string
	gate  *Gate
	store *memory.Store
	human *domain.Agent
	tasks *services.TaskService
}

func newTasksEnv(t *testing.T) *tasksEnv {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	st := memory.NewStore()
	idSvc := services.NewIdentityService(&mockActorRepo{}, &mockIdentityRepo{}, &mockGraphRepo{}, &mockOpRepo{})
	tasks := services.NewTaskService(st.Tasks(), nil)
	projects := services.NewProjectService(st.Projects(), nil)
	gate := &Gate{Agents: services.NewAgentService(st.Agents(), "boot-token", services.WithHumanToken("owner-token")), Gateway: services.NewGatewayService(st.Approvals(), st.Audit())}
	srv := httptest.NewServer(NewHandler(config.Config{AgentToken: "boot-token"}, logger, nil, nil, idSvc, nil, WithGate(gate), WithTasks(projects, tasks)))
	t.Cleanup(srv.Close)
	human, _ := gate.Agents.Authenticate(context.Background(), "owner-token")
	return &tasksEnv{url: srv.URL, gate: gate, store: st, human: human, tasks: tasks}
}

func (e *tasksEnv) agent(t *testing.T, name string, grants ...domain.Grant) *mcpsdk.ClientSession {
	t.Helper()
	_, tok, err := e.gate.Agents.Create(context.Background(), e.human, services.NewAgent{Name: name, Grants: grants})
	if err != nil {
		t.Fatal(err)
	}
	return (&gateEnv{url: e.url}).connect(t, tok)
}

func structured(t *testing.T, res *mcpsdk.CallToolResult) map[string]any {
	t.Helper()
	if res.IsError {
		t.Fatalf("tool error: %s", text(res))
	}
	raw, _ := json.Marshal(res.StructuredContent)
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestTaskToolsSchemasAndAnnotations(t *testing.T) {
	e := newTasksEnv(t)
	cs := (&gateEnv{url: e.url}).connect(t, "boot-token")
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]*mcpsdk.Tool{}
	for _, tool := range res.Tools {
		seen[tool.Name] = tool
	}
	for _, name := range []string{"kb.manage_project", "kb.manage_task", "kb.list_tasks"} {
		tool := seen[name]
		if tool == nil {
			t.Fatalf("missing tool %s", name)
		}
		if tool.Description == "" || tool.OutputSchema == nil {
			t.Errorf("%s: description and outputSchema required", name)
		}
		a := tool.Annotations
		if a == nil || a.Title == "" || a.DestructiveHint == nil || *a.DestructiveHint || a.OpenWorldHint == nil || *a.OpenWorldHint {
			t.Errorf("%s: explicit non-destructive closed-world annotations required: %+v", name, a)
			continue
		}
		if a.ReadOnlyHint != (name == "kb.list_tasks") || (a.ReadOnlyHint && !a.IdempotentHint) {
			t.Errorf("%s: readOnly=%v idempotent=%v", name, a.ReadOnlyHint, a.IdempotentHint)
		}
		raw, _ := json.Marshal(tool.InputSchema)
		var schema map[string]any
		_ = json.Unmarshal(raw, &schema)
		checkSchema(t, name, "", schema)
		if req, _ := schema["required"].([]any); len(req) > 0 {
			for _, r := range req {
				if r == "token" {
					t.Errorf("%s: token must not be required", name)
				}
			}
		}
	}
}

func TestInstructionsRouteTaskIntents(t *testing.T) {
	for _, want := range []string{"kb.manage_task", "kb.list_tasks", "kb.manage_project", "todo"} {
		if !strings.Contains(serverInstructions, want) {
			t.Errorf("serverInstructions must mention %q", want)
		}
	}
}

func TestCapabilityMappingForTaskTools(t *testing.T) {
	for _, c := range []struct {
		tool, action, want string
	}{
		{"kb.manage_project", "create", "kb.projects:write"},
		{"kb.manage_project", "update", "kb.projects:write"},
		{"kb.manage_project", "get", "kb.projects:read"},
		{"kb.manage_project", "list", "kb.projects:read"},
		{"kb.manage_task", "create", "kb.tasks:write"},
		{"kb.manage_task", "update", "kb.tasks:write"},
		{"kb.manage_task", "move", "kb.tasks:write"},
		{"kb.manage_task", "complete", "kb.tasks:write"},
		{"kb.manage_task", "get", "kb.tasks:read"},
		{"kb.manage_task", "", "kb.tasks:write"},
		{"kb.list_tasks", "", "kb.tasks:read"},
	} {
		if got := capabilityFor(c.tool, map[string]any{"action": c.action}); got != c.want {
			t.Errorf("%s/%s: got %s want %s", c.tool, c.action, got, c.want)
		}
	}
}

func TestTaskToolsEndToEnd(t *testing.T) {
	e := newTasksEnv(t)
	cs := (&gateEnv{url: e.url}).connect(t, "boot-token") // bootstrap admin holds kb.*

	proj := structured(t, call(t, cs, "kb.manage_project", map[string]any{"action": "create", "name": "Launch", "description": "d"}))
	if proj["status"] != "project_created" {
		t.Fatalf("project create: %v", proj)
	}
	projectID := proj["project"].(map[string]any)["id"].(string)
	if res := call(t, cs, "kb.manage_project", map[string]any{"action": "create"}); !res.IsError {
		t.Error("project without name must fail")
	}
	upd := structured(t, call(t, cs, "kb.manage_project", map[string]any{"action": "update", "project_id": projectID, "status": "paused", "name": "Launch 2"}))
	if p := upd["project"].(map[string]any); p["status"] != "paused" || p["name"] != "Launch 2" {
		t.Fatalf("project update: %v", upd)
	}
	if res := call(t, cs, "kb.manage_project", map[string]any{"action": "update"}); !res.IsError {
		t.Error("project update needs project_id")
	}
	got := structured(t, call(t, cs, "kb.manage_project", map[string]any{"action": "get", "project_id": projectID}))
	if got["project"].(map[string]any)["name"] != "Launch 2" {
		t.Fatalf("project get: %v", got)
	}
	if res := call(t, cs, "kb.manage_project", map[string]any{"action": "get", "project_id": "nope"}); !res.IsError {
		t.Error("missing project must fail")
	}
	list := structured(t, call(t, cs, "kb.manage_project", map[string]any{"action": "list", "status": "paused"}))
	if ps := list["projects"].([]any); len(ps) != 1 {
		t.Fatalf("project list: %v", list)
	}
	if res := call(t, cs, "kb.manage_project", map[string]any{"action": "bogus"}); !res.IsError {
		t.Error("unknown project action must fail")
	}

	created := structured(t, call(t, cs, "kb.manage_task", map[string]any{"action": "create", "title": "Write spec", "status": "next",
		"project_id": projectID, "due_at": "2026-12-07T09:00:00Z", "context": "@desk"}))
	if created["status"] != "task_created" {
		t.Fatalf("task create: %v", created)
	}
	task := created["task"].(map[string]any)
	id := task["id"].(string)
	if task["status"] != "next" || task["project_id"] != projectID {
		t.Fatalf("task: %v", task)
	}
	for name, args := range map[string]map[string]any{
		"no title":   {"action": "create"},
		"bad status": {"action": "create", "title": "x", "status": "bogus"},
		"bad due":    {"action": "create", "title": "x", "due_at": "soon"},
		"bad ref":    {"action": "create", "title": "x", "project_id": "ghost"},
		"no id":      {"action": "update", "title": "x"},
		"unknown id": {"action": "update", "task_id": "nope", "title": "x"},
		"bad clear":  {"action": "update", "task_id": id, "clear": []string{"title"}},
		"move no id": {"action": "move", "status": "next"},
		"move no st": {"action": "move", "task_id": id},
		"bad action": {"action": "bogus"},
		"get no id":  {"action": "get"},
		"get none":   {"action": "get", "task_id": "nope"},
		"done no id": {"action": "complete"},
	} {
		if res := call(t, cs, "kb.manage_task", args); !res.IsError {
			t.Errorf("%s must fail", name)
		}
	}

	upd2 := structured(t, call(t, cs, "kb.manage_task", map[string]any{"action": "update", "task_id": id, "title": "Write spec v2", "notes": "n",
		"assignee_actor_id": "alice", "clear": []string{"due_at", "context"}}))
	tk := upd2["task"].(map[string]any)
	if tk["title"] != "Write spec v2" || tk["notes"] != "n" || tk["assignee_actor_id"] != "alice" || tk["due_at"] != nil || tk["context"] != nil {
		t.Fatalf("task update: %v", tk)
	}

	second := structured(t, call(t, cs, "kb.manage_task", map[string]any{"action": "create", "title": "Second", "status": "next"}))["task"].(map[string]any)
	moved := structured(t, call(t, cs, "kb.manage_task", map[string]any{"action": "move", "task_id": second["id"], "status": "next", "position": 0}))["task"].(map[string]any)
	if moved["position"].(float64) != 0 {
		t.Fatalf("move to top: %v", moved)
	}
	appended := structured(t, call(t, cs, "kb.manage_task", map[string]any{"action": "move", "task_id": second["id"], "status": "waiting"}))["task"].(map[string]any)
	if appended["status"] != "waiting" || appended["position"].(float64) != 0 {
		t.Fatalf("move without position appends: %v", appended)
	}
	done := structured(t, call(t, cs, "kb.manage_task", map[string]any{"action": "complete", "task_id": id}))
	if d := done["task"].(map[string]any); d["status"] != "done" || d["completed_at"] == nil || done["status"] != "task_completed" {
		t.Fatalf("complete: %v", done)
	}
	fetched := structured(t, call(t, cs, "kb.manage_task", map[string]any{"action": "get", "task_id": id}))
	if fetched["task"].(map[string]any)["status"] != "done" {
		t.Fatalf("get: %v", fetched)
	}

	all := structured(t, call(t, cs, "kb.list_tasks", map[string]any{}))
	if all["count"].(float64) != 2 || len(all["tasks"].([]any)) != 2 {
		t.Fatalf("list: %v", all)
	}
	for q, want := range map[string]float64{
		`{"status":"waiting"}`:                  1,
		`{"project_id":"` + projectID + `"}`:    1,
		`{"assignee":"alice"}`:                  1,
		`{"due_before":"2026-01-01T00:00:00Z"}`: 0,
		`{"limit":1}`:                           1,
	} {
		var args map[string]any
		_ = json.Unmarshal([]byte(q), &args)
		if got := structured(t, call(t, cs, "kb.list_tasks", args)); got["count"].(float64) != want {
			t.Errorf("list %s: %v", q, got)
		}
	}
	if res := call(t, cs, "kb.list_tasks", map[string]any{"status": "bogus"}); !res.IsError {
		t.Error("bad status filter must fail")
	}
}

func TestTaskToolsAreGatedByCapability(t *testing.T) {
	e := newTasksEnv(t)
	allow := func(p string) domain.Grant { return domain.Grant{Pattern: p, Tier: domain.TierAllow} }
	reader := e.agent(t, "reader", allow("kb.tasks:read"), allow("kb.projects:read"))
	if res := call(t, reader, "kb.list_tasks", map[string]any{}); res.IsError {
		t.Fatalf("reader may list: %s", text(res))
	}
	if res := call(t, reader, "kb.manage_project", map[string]any{"action": "list"}); res.IsError {
		t.Fatalf("reader may list projects: %s", text(res))
	}
	for tool, args := range map[string]map[string]any{
		"kb.manage_task":    {"action": "create", "title": "x"},
		"kb.manage_project": {"action": "create", "name": "x"},
	} {
		if res := call(t, reader, tool, args); !res.IsError || !strings.Contains(text(res), "denied") {
			t.Errorf("%s: reader must be denied, got %s", tool, text(res))
		}
	}
	nobody := e.agent(t, "nobody", allow("kb.search:read"))
	if res := call(t, nobody, "kb.list_tasks", map[string]any{}); !res.IsError || !strings.Contains(text(res), "denied") {
		t.Errorf("no grant means denied: %s", text(res))
	}
	// Writes are audited with their capability.
	boot := (&gateEnv{url: e.url}).connect(t, "boot-token")
	call(t, boot, "kb.manage_task", map[string]any{"action": "create", "title": "audited"})
	entries, _ := e.gate.Gateway.ListAudit(context.Background(), "", 100)
	var found bool
	for _, en := range entries {
		found = found || (en.Tool == "kb.manage_task" && en.Capability == "kb.tasks:write" && en.ResultStatus == "ok")
	}
	if !found {
		t.Errorf("task write must be audited: %+v", entries)
	}
}

// An approve-tier task write is parked, and runs through the ungated
// executor (which must also serve the task tools) once a human approves it.
func TestApprovedTaskWriteRuns(t *testing.T) {
	e := newTasksEnv(t)
	limited := e.agent(t, "limited", domain.Grant{Pattern: "kb.tasks:write", Tier: domain.TierApprove})
	res := call(t, limited, "kb.manage_task", map[string]any{"action": "create", "title": "needs approval", "id": "t-approved"})
	body := structured(t, res)
	if body["status"] != "pending_approval" {
		t.Fatalf("want pending_approval: %v", body)
	}
	if tk, _ := e.store.Tasks().FindByID(context.Background(), "t-approved"); tk != nil {
		t.Fatal("must not run before approval")
	}
	if _, err := e.gate.Gateway.Decide(context.Background(), e.human, body["approval_id"].(string), true); err != nil {
		t.Fatal(err)
	}
	if tk, _ := e.store.Tasks().FindByID(context.Background(), "t-approved"); tk == nil || tk.Title != "needs approval" {
		t.Fatalf("approved call must have run: %+v", tk)
	}
}
