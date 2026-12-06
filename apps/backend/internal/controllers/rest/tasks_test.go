package rest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/services"
	"llm-wiki/apps/backend/internal/storage/memory"
)

// taskEnv is a guardEnv with the project/task routes wired to memory stores.
type taskEnv struct {
	*guardEnv
	st *memory.Store
}

func newTaskEnv(t *testing.T) *taskEnv {
	t.Helper()
	base, _, _, _ := setupServer()
	st := memory.NewStore()
	audit := &flakyAudit{Audit: st.Audit()}
	agents := services.NewAgentService(st.Agents(), "boot", services.WithHumanToken("owner"))
	gw := services.NewGatewayService(st.Approvals(), audit)
	base.WithAgents(agents, gw)
	base.WithTasks(
		services.NewProjectService(st.Projects(), nil),
		services.NewTaskService(st.Tasks(), nil),
		services.NewOverviewService(st.Tasks(), st.Projects(), &stubActors{}, gw.CountPending),
	)
	owner, _ := agents.Authenticate(context.Background(), "owner")
	return &taskEnv{guardEnv: &guardEnv{h: base.Handler(), agents: agents, gw: gw, audit: audit, owner: owner}, st: st}
}

type stubActors struct{}

func (stubActors) FindByName(context.Context, string) (*domain.Actor, error) { return nil, nil }
func (stubActors) Save(context.Context, *domain.Actor) error                 { return nil }
func (stubActors) List(context.Context, int) ([]*domain.Actor, error) {
	return []*domain.Actor{{ID: "p1", Kind: "person"}, {ID: "a1", Kind: "agent"}}, nil
}

func (e *taskEnv) do(t *testing.T, method, path, body string, want int) *httptest.ResponseRecorder {
	t.Helper()
	rec := serve(e.h, method, path, "boot", body)
	if rec.Code != want {
		t.Fatalf("%s %s: got %d want %d: %s", method, path, rec.Code, want, rec.Body)
	}
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body, err)
	}
	return v
}

func TestProjectRoutes(t *testing.T) {
	e := newTaskEnv(t)
	e.do(t, "POST", "/api/v1/projects", `{"name":""}`, http.StatusBadRequest)
	e.do(t, "POST", "/api/v1/projects", `not json`, http.StatusBadRequest)
	rec := e.do(t, "POST", "/api/v1/projects", `{"name":"Launch","description":"d","metadata":{"k":"v"}}`, http.StatusCreated)
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("content type %q", ct)
	}
	p := decode[map[string]any](t, rec)
	for _, k := range []string{"id", "name", "status", "description", "metadata", "created_at", "updated_at"} {
		if _, ok := p[k]; !ok {
			t.Errorf("project missing %q: %v", k, p)
		}
	}
	if p["status"] != "active" || p["name"] != "Launch" {
		t.Errorf("project: %v", p)
	}
	if _, err := time.Parse(time.RFC3339, p["created_at"].(string)); err != nil {
		t.Errorf("created_at must be RFC3339: %v", err)
	}
	id := p["id"].(string)

	got := decode[domain.Project](t, e.do(t, "GET", "/api/v1/projects/"+id, "", http.StatusOK))
	if got.Name != "Launch" {
		t.Errorf("get: %+v", got)
	}
	e.do(t, "GET", "/api/v1/projects/nope", "", http.StatusNotFound)
	e.do(t, "PATCH", "/api/v1/projects/nope", `{"name":"x"}`, http.StatusNotFound)
	e.do(t, "PATCH", "/api/v1/projects/"+id, `{"status":"bogus"}`, http.StatusBadRequest)
	e.do(t, "PATCH", "/api/v1/projects/"+id, `{`, http.StatusBadRequest)
	upd := decode[domain.Project](t, e.do(t, "PATCH", "/api/v1/projects/"+id, `{"status":"paused","name":"Launch 2"}`, http.StatusOK))
	if upd.Status != domain.ProjectPaused || upd.Name != "Launch 2" {
		t.Errorf("patch: %+v", upd)
	}
	list := decode[[]domain.Project](t, e.do(t, "GET", "/api/v1/projects", "", http.StatusOK))
	if len(list) != 1 {
		t.Errorf("list: %+v", list)
	}
	if got := decode[[]domain.Project](t, e.do(t, "GET", "/api/v1/projects?status=done", "", http.StatusOK)); got == nil || len(got) != 0 {
		t.Errorf("empty list must be [] not null: %v", got)
	}
	e.do(t, "GET", "/api/v1/projects?status=bogus", "", http.StatusBadRequest)
}

func TestTaskRoutes(t *testing.T) {
	e := newTaskEnv(t)
	proj := decode[domain.Project](t, e.do(t, "POST", "/api/v1/projects", `{"name":"P"}`, http.StatusCreated))
	e.do(t, "POST", "/api/v1/tasks", `{"title":""}`, http.StatusBadRequest)
	e.do(t, "POST", "/api/v1/tasks", `{"title":"x","project_id":"ghost"}`, http.StatusBadRequest)
	e.do(t, "POST", "/api/v1/tasks", `{"title":"x","due_at":"soon"}`, http.StatusBadRequest)
	rec := e.do(t, "POST", "/api/v1/tasks", `{"title":"Write","status":"next","project_id":"`+proj.ID+`","assignee_actor_id":"p1","due_at":"2026-12-07T09:00:00Z","context":"@desk"}`, http.StatusCreated)
	raw := decode[map[string]any](t, rec)
	for _, k := range []string{"id", "title", "notes", "status", "project_id", "assignee_actor_id", "context", "due_at", "position", "created_at", "updated_at"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("task missing %q: %v", k, raw)
		}
	}
	for _, k := range []string{"waiting_on_actor_id", "scheduled_at", "completed_at"} {
		if _, ok := raw[k]; ok {
			t.Errorf("unset optional %q must be omitted: %v", k, raw)
		}
	}
	id := raw["id"].(string)
	b := decode[domain.Task](t, e.do(t, "POST", "/api/v1/tasks", `{"title":"Second","status":"next"}`, http.StatusCreated))
	if b.Position != 1 {
		t.Errorf("appended position: %v", b.Position)
	}
	c := decode[domain.Task](t, e.do(t, "POST", "/api/v1/tasks", `{"title":"Inbox one"}`, http.StatusCreated))

	if got := decode[domain.Task](t, e.do(t, "GET", "/api/v1/tasks/"+id, "", http.StatusOK)); got.Title != "Write" {
		t.Errorf("get: %+v", got)
	}
	e.do(t, "GET", "/api/v1/tasks/nope", "", http.StatusNotFound)
	e.do(t, "PATCH", "/api/v1/tasks/nope", `{"title":"x"}`, http.StatusNotFound)
	e.do(t, "PATCH", "/api/v1/tasks/"+id, `{"title":""}`, http.StatusBadRequest)
	e.do(t, "PATCH", "/api/v1/tasks/"+id, `{`, http.StatusBadRequest)
	upd := decode[domain.Task](t, e.do(t, "PATCH", "/api/v1/tasks/"+id, `{"notes":"hi","due_at":"","status":"waiting","waiting_on_actor_id":"p1"}`, http.StatusOK))
	if upd.Notes != "hi" || upd.DueAt != nil || upd.Status != domain.TaskWaiting || upd.WaitingOnActorID != "p1" {
		t.Errorf("patch: %+v", upd)
	}

	// Filters.
	ids := func(q string) []string {
		var out []string
		for _, tk := range decode[[]domain.Task](t, e.do(t, "GET", "/api/v1/tasks"+q, "", http.StatusOK)) {
			out = append(out, tk.ID)
		}
		return out
	}
	if got := ids("?status=next"); len(got) != 1 || got[0] != b.ID {
		t.Errorf("status filter: %v", got)
	}
	if got := ids("?project_id=" + proj.ID); len(got) != 1 || got[0] != id {
		t.Errorf("project filter: %v", got)
	}
	if got := ids("?assignee=p1"); len(got) != 1 || got[0] != id {
		t.Errorf("assignee filter: %v", got)
	}
	e.do(t, "POST", "/api/v1/tasks", `{"title":"Due soon","due_at":"2026-12-01T00:00:00Z"}`, http.StatusCreated)
	if got := ids("?due_before=2026-12-02T00:00:00Z"); len(got) != 1 {
		t.Errorf("due_before filter: %v", got)
	}
	if got := ids("?limit=2"); len(got) != 2 {
		t.Errorf("limit: %v", got)
	}
	e.do(t, "GET", "/api/v1/tasks?status=bogus", "", http.StatusBadRequest)
	e.do(t, "GET", "/api/v1/tasks?due_before=nope", "", http.StatusBadRequest)

	// Move.
	mv := decode[domain.Task](t, e.do(t, "POST", "/api/v1/tasks/"+c.ID+"/move", `{"status":"next","position":0}`, http.StatusOK))
	if mv.Status != domain.TaskNext || mv.Position != 0 {
		t.Errorf("move: %+v", mv)
	}
	done := decode[domain.Task](t, e.do(t, "POST", "/api/v1/tasks/"+c.ID+"/move", `{"status":"done","position":0}`, http.StatusOK))
	if done.CompletedAt == nil {
		t.Errorf("done must set completed_at: %+v", done)
	}
	app := decode[domain.Task](t, e.do(t, "POST", "/api/v1/tasks/"+c.ID+"/move", `{"status":"inbox"}`, http.StatusOK))
	if app.Status != domain.TaskInbox || app.CompletedAt != nil {
		t.Errorf("move without position appends and reopens: %+v", app)
	}
	e.do(t, "POST", "/api/v1/tasks/nope/move", `{"status":"next","position":0}`, http.StatusNotFound)
	e.do(t, "POST", "/api/v1/tasks/"+c.ID+"/move", `{"status":"bogus","position":0}`, http.StatusBadRequest)
	e.do(t, "POST", "/api/v1/tasks/"+c.ID+"/move", `{"position":1}`, http.StatusBadRequest)
	e.do(t, "POST", "/api/v1/tasks/"+c.ID+"/move", `{`, http.StatusBadRequest)
}

func TestOverviewRoute(t *testing.T) {
	e := newTaskEnv(t)
	e.do(t, "POST", "/api/v1/projects", `{"name":"P"}`, http.StatusCreated)
	e.do(t, "POST", "/api/v1/tasks", `{"title":"a"}`, http.StatusCreated)
	e.do(t, "POST", "/api/v1/tasks", `{"title":"b","status":"next","due_at":"2000-01-01T00:00:00Z"}`, http.StatusCreated)
	// A parked approval is counted.
	if _, err := e.gw.Park(context.Background(), e.owner, "kb.manage_identity", "kb.identity:write", json.RawMessage(`{"action":"x"}`)); err != nil {
		t.Fatal(err)
	}
	var ov struct {
		Counts           map[string]int `json:"counts"`
		PendingApprovals int            `json:"pending_approvals"`
		OverdueTasks     int            `json:"overdue_tasks"`
		DueToday         int            `json:"due_today"`
		InboxCount       int            `json:"inbox_count"`
	}
	rec := e.do(t, "GET", "/api/v1/overview", "", http.StatusOK)
	if err := json.Unmarshal(rec.Body.Bytes(), &ov); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"inbox", "next", "waiting", "someday", "done", "projects", "people"} {
		if _, ok := ov.Counts[k]; !ok {
			t.Errorf("counts missing %q: %v", k, ov.Counts)
		}
	}
	if ov.Counts["inbox"] != 1 || ov.Counts["next"] != 1 || ov.Counts["projects"] != 1 || ov.Counts["people"] != 1 ||
		ov.PendingApprovals != 1 || ov.OverdueTasks != 1 || ov.InboxCount != 1 {
		t.Errorf("overview: %s", rec.Body)
	}
}

func TestTaskRoutesCapabilities(t *testing.T) {
	e := newTaskEnv(t)
	allow := func(p string) domain.Grant { return domain.Grant{Pattern: p, Tier: domain.TierAllow} }
	tasksRead := e.token(t, "tasks-r", allow("kb.tasks:read"))
	tasksWrite := e.token(t, "tasks-w", allow("kb.tasks:write"))
	projRead := e.token(t, "proj-r", allow("kb.projects:read"))
	projWrite := e.token(t, "proj-w", allow("kb.projects:write"))
	e.do(t, "POST", "/api/v1/projects", `{"name":"P","id":"p1"}`, http.StatusCreated)
	e.do(t, "POST", "/api/v1/tasks", `{"title":"T","id":"t1"}`, http.StatusCreated)

	for _, c := range []struct {
		method, path, body, token string
		want                      int
	}{
		{"GET", "/api/v1/tasks", "", tasksRead, 200},
		{"GET", "/api/v1/tasks/t1", "", tasksRead, 200},
		{"GET", "/api/v1/overview", "", tasksRead, 200},
		{"POST", "/api/v1/tasks", `{"title":"x"}`, tasksRead, 403},
		{"PATCH", "/api/v1/tasks/t1", `{"title":"x"}`, tasksRead, 403},
		{"POST", "/api/v1/tasks/t1/move", `{"status":"next"}`, tasksRead, 403},
		{"POST", "/api/v1/tasks", `{"title":"x"}`, tasksWrite, 201},
		{"PATCH", "/api/v1/tasks/t1", `{"title":"y"}`, tasksWrite, 200},
		{"POST", "/api/v1/tasks/t1/move", `{"status":"next"}`, tasksWrite, 200},
		{"GET", "/api/v1/tasks", "", tasksWrite, 403},
		{"GET", "/api/v1/overview", "", tasksWrite, 403},
		{"GET", "/api/v1/tasks", "", projRead, 403},
		{"GET", "/api/v1/projects", "", projRead, 200},
		{"GET", "/api/v1/projects/p1", "", projRead, 200},
		{"POST", "/api/v1/projects", `{"name":"x"}`, projRead, 403},
		{"PATCH", "/api/v1/projects/p1", `{"name":"x"}`, projRead, 403},
		{"POST", "/api/v1/projects", `{"name":"x"}`, projWrite, 201},
		{"PATCH", "/api/v1/projects/p1", `{"name":"z"}`, projWrite, 200},
		{"GET", "/api/v1/projects", "", projWrite, 403},
		{"GET", "/api/v1/projects", "", "", 401},
		{"GET", "/api/v1/tasks", "", "wrong", 401},
	} {
		if rec := serve(e.h, c.method, c.path, c.token, c.body); rec.Code != c.want {
			t.Errorf("%s %s: got %d want %d (%s)", c.method, c.path, rec.Code, c.want, rec.Body)
		}
	}
	// Mutations are audited with their capability.
	entries, _ := e.gw.ListAudit(context.Background(), "", 500)
	seen := map[string]bool{}
	for _, en := range entries {
		seen[en.Capability+" "+en.Tool+" "+en.ResultStatus] = true
	}
	for _, want := range []string{
		"kb.tasks:write POST /api/v1/tasks ok",
		"kb.tasks:write POST /api/v1/tasks/{id}/move ok",
		"kb.projects:write PATCH /api/v1/projects/{id} ok",
		"kb.tasks:read GET /api/v1/overview ok",
		"kb.projects:write POST /api/v1/projects denied",
	} {
		if !seen[want] {
			t.Errorf("missing audit row %q in %v", want, seen)
		}
	}
}

type bearerRT string

func (b bearerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

// The MCP endpoint serves the task tools whenever tasks are enabled, gated or
// not, and a call through MCP reaches the same stores as REST.
func TestMCPEndpointServesTaskTools(t *testing.T) {
	for _, gated := range []bool{false, true} {
		base, _, _, _ := setupServer()
		st := memory.NewStore()
		token := testToken
		if gated {
			base.WithAgents(services.NewAgentService(st.Agents(), "boot"), services.NewGatewayService(st.Approvals(), st.Audit()))
			token = "boot"
		}
		base.WithTasks(services.NewProjectService(st.Projects(), nil), services.NewTaskService(st.Tasks(), nil),
			services.NewOverviewService(st.Tasks(), st.Projects(), &stubActors{}, nil))
		srv := httptest.NewServer(base.Handler())
		cs, err := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "t", Version: "1"}, nil).Connect(context.Background(),
			&mcpsdk.StreamableClientTransport{Endpoint: srv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearerRT(token)}}, nil)
		if err != nil {
			t.Fatalf("gated=%v connect: %v", gated, err)
		}
		tools, _ := cs.ListTools(context.Background(), nil)
		names := map[string]bool{}
		for _, tool := range tools.Tools {
			names[tool.Name] = true
		}
		for _, want := range []string{"kb.manage_task", "kb.manage_project", "kb.list_tasks"} {
			if !names[want] {
				t.Errorf("gated=%v: missing tool %s", gated, want)
			}
		}
		res, err := cs.CallTool(context.Background(), &mcpsdk.CallToolParams{Name: "kb.manage_task", Arguments: map[string]any{"action": "create", "title": "via mcp", "id": "t-mcp"}})
		if err != nil || res.IsError {
			t.Fatalf("gated=%v create: %v %+v", gated, err, res)
		}
		if tk, _ := st.Tasks().FindByID(context.Background(), "t-mcp"); tk == nil {
			t.Errorf("gated=%v: task not stored", gated)
		}
		cs.Close()
		srv.Close()
	}
}

func TestTaskRoutesLegacyTokenMode(t *testing.T) {
	base, _, _, _ := setupServer()
	st := memory.NewStore()
	base.WithTasks(services.NewProjectService(st.Projects(), nil), services.NewTaskService(st.Tasks(), nil),
		services.NewOverviewService(st.Tasks(), st.Projects(), &stubActors{}, nil))
	h := base.Handler()
	if rec := serve(h, "GET", "/api/v1/tasks", "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("no token: %d", rec.Code)
	}
	if rec := serve(h, "GET", "/api/v1/tasks", testToken, ""); rec.Code != http.StatusOK {
		t.Errorf("shared token: %d", rec.Code)
	}
	rec := serve(h, "GET", "/api/v1/overview", testToken, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"pending_approvals":0`) {
		t.Errorf("overview without approval queue: %d %s", rec.Code, rec.Body)
	}
}

func TestTaskRoutesInternalErrors(t *testing.T) {
	base, _, _, _ := setupServer()
	st := memory.NewStore()
	failing := &brokenTasks{}
	base.WithTasks(services.NewProjectService(brokenProjects{}, nil), services.NewTaskService(failing, nil),
		services.NewOverviewService(failing, brokenProjects{}, &stubActors{}, nil))
	h := base.Handler()
	_ = st
	for _, r := range []struct{ method, path, body string }{
		{"GET", "/api/v1/tasks", ""},
		{"GET", "/api/v1/tasks/x", ""},
		{"POST", "/api/v1/tasks", `{"title":"x"}`},
		{"GET", "/api/v1/projects", ""},
		{"GET", "/api/v1/projects/x", ""},
		{"POST", "/api/v1/projects", `{"name":"x"}`},
		{"GET", "/api/v1/overview", ""},
	} {
		rec := serve(h, r.method, r.path, testToken, r.body)
		if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "store down") {
			t.Errorf("%s %s: %d %q (must be 500 without leaking the cause)", r.method, r.path, rec.Code, rec.Body)
		}
	}
}
