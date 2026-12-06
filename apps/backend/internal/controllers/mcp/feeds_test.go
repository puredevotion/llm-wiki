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

type feedsEnv struct {
	*tasksEnv
}

func newFeedsEnv(t *testing.T) *feedsEnv {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	st := memory.NewStore()
	idSvc := services.NewIdentityService(&mockActorRepo{}, &mockIdentityRepo{}, &mockGraphRepo{}, &mockOpRepo{})
	tasks := services.NewTaskService(st.Tasks(), nil)
	projects := services.NewProjectService(st.Projects(), nil)
	companies := services.NewCompanyService(st.Companies(), st.EventLinks(), st.Timeline(), nil)
	feeds := services.NewFeedImportService(companies, projects, st.Timeline(), st.EventLinks(), nil, nil)
	gate := &Gate{Agents: services.NewAgentService(st.Agents(), "boot-token", services.WithHumanToken("owner-token")), Gateway: services.NewGatewayService(st.Approvals(), st.Audit())}
	srv := httptest.NewServer(NewHandler(config.Config{AgentToken: "boot-token"}, logger, nil, nil, idSvc, nil,
		WithGate(gate), WithTasks(projects, tasks), WithFeeds(companies, feeds)))
	t.Cleanup(srv.Close)
	human, _ := gate.Agents.Authenticate(context.Background(), "owner-token")
	return &feedsEnv{&tasksEnv{url: srv.URL, gate: gate, store: st, human: human, tasks: tasks}}
}

func feedArgs() map[string]any {
	return map[string]any{
		"feed":   "Humanoid Weekly",
		"window": map[string]any{"start": "2026-11-30", "end": "2026-12-06"},
		"events": []any{
			map[string]any{"title": "Figure raises Series C", "occurred_at": "2026-12-02", "summary": "USD 1bn.",
				"companies": []any{map[string]any{"name": "Figure AI Inc.", "role": "issuer"}}},
		},
		"companies": []any{map[string]any{"name": "Figure AI", "country": "US", "sector": "Robotics"}},
	}
}

func TestFeedToolsSchemasAndAnnotations(t *testing.T) {
	e := newFeedsEnv(t)
	cs := (&gateEnv{url: e.url}).connect(t, "boot-token")
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]*mcpsdk.Tool{}
	for _, tool := range res.Tools {
		seen[tool.Name] = tool
	}
	for _, name := range []string{"kb.import_feed", "kb.manage_company"} {
		tool := seen[name]
		if tool == nil {
			t.Fatalf("missing tool %s", name)
		}
		if tool.Description == "" || tool.OutputSchema == nil {
			t.Errorf("%s: description and outputSchema required", name)
		}
		a := tool.Annotations
		if a == nil || a.Title == "" || a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint || a.OpenWorldHint == nil || *a.OpenWorldHint {
			t.Errorf("%s: annotations: %+v", name, a)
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
	if !seen["kb.import_feed"].Annotations.IdempotentHint {
		t.Error("kb.import_feed must be idempotent")
	}
	for _, want := range []string{"kb.manage_company", "kb.import_feed", "what happened with company"} {
		if !strings.Contains(serverInstructions, want) {
			t.Errorf("serverInstructions must mention %q", want)
		}
	}
}

func TestCapabilityMappingForFeedTools(t *testing.T) {
	for _, c := range []struct{ tool, action, want string }{
		{"kb.import_feed", "", "kb.feeds:write"},
		{"kb.manage_company", "get", "kb.companies:read"},
		{"kb.manage_company", "list", "kb.companies:read"},
		{"kb.manage_company", "upsert", "kb.companies:write"},
		{"kb.manage_company", "", "kb.companies:write"},
	} {
		if got := capabilityFor(c.tool, map[string]any{"action": c.action}); got != c.want {
			t.Errorf("%s/%s: got %s want %s", c.tool, c.action, got, c.want)
		}
	}
}

func TestFeedToolsEndToEnd(t *testing.T) {
	e := newFeedsEnv(t)
	ctx := context.Background()
	importer := e.agent(t, "importer", domain.Grant{Pattern: "kb.feeds:write", Tier: domain.TierAllow},
		domain.Grant{Pattern: "kb.companies:read", Tier: domain.TierAllow})
	call := func(cs *mcpsdk.ClientSession, tool string, args map[string]any) *mcpsdk.CallToolResult {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	out := structured(t, call(importer, "kb.import_feed", feedArgs()))
	if out["created_events"] != 1.0 || out["created_companies"] != 1.0 || out["project_id"] == "" {
		t.Fatalf("import: %v", out)
	}
	again := structured(t, call(importer, "kb.import_feed", feedArgs()))
	if again["created_events"] != 0.0 || again["unchanged_events"] != 1.0 {
		t.Fatalf("idempotent: %v", again)
	}
	bad := feedArgs()
	bad["events"] = []any{map[string]any{"title": "x", "occurred_at": "2026-12-01", "meta": map[string]any{"api_key": "s3cret"}}}
	if res := call(importer, "kb.import_feed", bad); !res.IsError || !strings.Contains(text(res), "additional properties") {
		t.Fatalf("undeclared (credential) keys must be refused by the schema: %s", text(res))
	}
	invalid := feedArgs()
	invalid["feed"] = ""
	if res := call(importer, "kb.import_feed", invalid); !res.IsError {
		t.Fatal("missing feed must fail")
	}

	prof := structured(t, call(importer, "kb.manage_company", map[string]any{"action": "get", "company": "figure ai"}))
	p, _ := prof["profile"].(map[string]any)
	evs, _ := p["events"].([]any)
	if p == nil || len(evs) != 1 || p["company"].(map[string]any)["country"] != "US" {
		t.Fatalf("get: %v", prof)
	}
	list := structured(t, call(importer, "kb.manage_company", map[string]any{"action": "list", "query": "fig"}))
	if cos, _ := list["companies"].([]any); len(cos) != 1 {
		t.Fatalf("list: %v", list)
	}
	// Upsert needs kb.companies:write, which the importer lacks.
	if res := call(importer, "kb.manage_company", map[string]any{"action": "upsert", "name": "X"}); !res.IsError || !strings.Contains(text(res), "denied") {
		t.Fatalf("upsert must be denied: %s", text(res))
	}
	admin := (&gateEnv{url: e.url}).connect(t, "boot-token")
	up := structured(t, call(admin, "kb.manage_company", map[string]any{"action": "upsert", "name": "Agility Robotics, Inc.", "parent": "Agility Group", "sector": "Robotics"}))
	if c, _ := up["company"].(map[string]any); c == nil || c["name"] != "Agility Robotics, Inc." || c["parent_id"] == nil {
		t.Fatalf("upsert: %v", up)
	}
	if res := call(admin, "kb.manage_company", map[string]any{"action": "bogus"}); !res.IsError {
		t.Fatal("unknown action")
	}
	if res := call(admin, "kb.manage_company", map[string]any{"action": "get", "company": "nobody"}); !res.IsError {
		t.Fatal("unknown company")
	}

	// The gate audited each call with the mapped capability.
	rows, _ := e.gate.Gateway.ListAudit(ctx, "", 200)
	caps := map[string]bool{}
	for _, r := range rows {
		caps[r.Tool+" "+r.Capability+" "+r.Decision] = true
	}
	for _, want := range []string{"kb.import_feed kb.feeds:write allow", "kb.manage_company kb.companies:read allow", "kb.manage_company kb.companies:write deny"} {
		if !caps[want] {
			t.Errorf("missing audit %q in %v", want, caps)
		}
	}
}

func TestFeedHandlersRejectBadToken(t *testing.T) {
	st := memory.NewStore()
	companies := services.NewCompanyService(st.Companies(), st.EventLinks(), st.Timeline(), nil)
	feeds := services.NewFeedImportService(companies, services.NewProjectService(st.Projects(), nil), st.Timeline(), st.EventLinks(), nil, nil)
	if _, _, err := importFeedHandler(feeds, "secret")(context.Background(), nil, ImportFeedInput{Token: "wrong"}); err == nil {
		t.Error("import with a bad token")
	}
	if _, _, err := manageCompanyHandler(companies, "secret")(context.Background(), nil, ManageCompanyInput{Token: "wrong"}); err == nil {
		t.Error("company with a bad token")
	}
	// Legacy (ungated) mode with the right token works without a request.
	if _, out, err := importFeedHandler(feeds, "secret")(context.Background(), nil, ImportFeedInput{Token: "secret", Feed: "F",
		Window: services.FeedWindow{Start: "2026-12-01", End: "2026-12-01"}}); err != nil || out.ProjectID == "" {
		t.Errorf("legacy import: %+v %v", out, err)
	}
}

func TestTimelineAcceptsNewsKind(t *testing.T) {
	if _, err := (&EventInput{Kind: "news", Title: "x"}).toDomain(); err != nil {
		t.Fatal(err)
	}
	if _, err := (&EventInput{Kind: "gossip", Title: "x"}).toDomain(); err == nil || !strings.Contains(err.Error(), "news") {
		t.Fatalf("error must list news: %v", err)
	}
}
