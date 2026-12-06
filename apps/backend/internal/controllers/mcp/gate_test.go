package mcp

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"llm-wiki/apps/backend/internal/config"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/policy"
	"llm-wiki/apps/backend/internal/services"
	"llm-wiki/apps/backend/internal/storage/memory"
)

type countingActorRepo struct {
	mockActorRepo
	saves atomic.Int32
}

func (c *countingActorRepo) Save(ctx context.Context, a *domain.Actor) error {
	c.saves.Add(1)
	return nil
}

type gateEnv struct {
	url      string
	gate     *Gate
	actors   *countingActorRepo
	store    *memory.Store
	human    *domain.Agent // the bootstrap human principal
	limited  string        // token of agent with approve-tier identity writes
	operator string // token of agent with exact admin grants
}

func adminGrants() []domain.Grant {
	var out []domain.Grant
	for _, c := range policy.AdminCapabilities() {
		out = append(out, domain.Grant{Pattern: c, Tier: domain.TierAllow})
	}
	return out
}

func newGateEnv(t *testing.T) *gateEnv {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	st := memory.NewStore()
	actors := &countingActorRepo{}
	idSvc := services.NewIdentityService(actors, &mockIdentityRepo{}, &mockGraphRepo{}, &mockOpRepo{})
	gate := &Gate{Agents: services.NewAgentService(st.Agents(), "boot-token", services.WithHumanToken("owner-token")), Gateway: services.NewGatewayService(st.Approvals(), st.Audit())}
	srv := httptest.NewServer(NewHandler(config.Config{AgentToken: "boot-token"}, logger, nil, nil, idSvc, nil, WithGate(gate)))
	t.Cleanup(srv.Close)
	_, token, err := gate.Agents.Create(context.Background(), "limited", []domain.Grant{
		{Pattern: "kb.search:read", Tier: domain.TierAllow},
		{Pattern: "kb.identity:write", Tier: domain.TierApprove},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, op, err := gate.Agents.Create(context.Background(), "operator", adminGrants())
	if err != nil {
		t.Fatal(err)
	}
	human, _ := gate.Agents.Authenticate(context.Background(), "owner-token")
	return &gateEnv{url: srv.URL, gate: gate, actors: actors, store: st, human: human, limited: token, operator: op}
}

func (e *gateEnv) connect(t *testing.T, token string) *mcpsdk.ClientSession {
	t.Helper()
	cs, err := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "t", Version: "1"}, nil).Connect(context.Background(),
		&mcpsdk.StreamableClientTransport{Endpoint: e.url, HTTPClient: &http.Client{Transport: bearerRT{token}}}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func call(t *testing.T, cs *mcpsdk.ClientSession, tool string, args map[string]any) *mcpsdk.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcpsdk.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	return res
}

func text(res *mcpsdk.CallToolResult) string {
	b, _ := json.Marshal(res.Content)
	return string(b)
}

var createActorArgs = map[string]any{"action": "create_actor", "actor": map[string]any{"display_name": "Alice", "kind": "person"}, "token": "super-secret-arg"}

func TestGateRejectsUnknownAndRevokedTokens(t *testing.T) {
	e := newGateEnv(t)
	for _, tok := range []string{"", "wrong"} {
		_, err := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "t", Version: "1"}, nil).Connect(context.Background(),
			&mcpsdk.StreamableClientTransport{Endpoint: e.url, HTTPClient: &http.Client{Transport: bearerRT{tok}}}, nil)
		if err == nil {
			t.Errorf("token %q must not connect", tok)
		}
	}
	agents, _ := e.gate.Agents.List(context.Background())
	var id string
	for _, a := range agents {
		if a.Name == "limited" {
			id = a.ID
		}
	}
	if err := e.gate.Agents.Revoke(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if _, err := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "t", Version: "1"}, nil).Connect(context.Background(),
		&mcpsdk.StreamableClientTransport{Endpoint: e.url, HTTPClient: &http.Client{Transport: bearerRT{e.limited}}}, nil); err == nil {
		t.Error("revoked agent must not connect")
	}
}

func TestGateBootstrapAdminKeepsWorking(t *testing.T) {
	e := newGateEnv(t)
	cs := e.connect(t, "boot-token")
	res := call(t, cs, "kb.manage_identity", createActorArgs)
	if res.IsError || e.actors.saves.Load() != 1 {
		t.Fatalf("admin write failed: %s", text(res))
	}
	entries, _ := e.gate.Gateway.ListAudit(context.Background(), "", 10)
	if len(entries) != 1 || entries[0].Decision != "allow" || entries[0].ResultStatus != "ok" || entries[0].Capability != "kb.identity:write" || entries[0].AgentID != "admin" {
		t.Fatalf("audit: %+v", entries)
	}
	dump, _ := json.Marshal(entries)
	if strings.Contains(string(dump), "super-secret-arg") || strings.Contains(string(dump), "Alice") {
		t.Errorf("audit must not contain argument content: %s", dump)
	}
}

// The bootstrap admin holds kb.* only; that wildcard must not reach the
// admin namespace.
func TestGateBootstrapAdminHasNoAdminCapabilities(t *testing.T) {
	e := newGateEnv(t)
	cs := e.connect(t, "boot-token")
	for _, tool := range []string{"kb.audit_log", "kb.list_approvals", "kb.manage_agents"} {
		res := call(t, cs, tool, map[string]any{"action": "list"})
		if !res.IsError || !strings.Contains(text(res), "denied") {
			t.Errorf("%s must be denied for kb.* holder: %s", tool, text(res))
		}
	}
	res := call(t, cs, "kb.decide_approval", map[string]any{"approval_id": "x", "decision": "approve"})
	if !res.IsError || !strings.Contains(text(res), "denied") {
		t.Errorf("decide must be denied for kb.* holder: %s", text(res))
	}
}

func TestGateDeniesWithoutGrant(t *testing.T) {
	e := newGateEnv(t)
	cs := e.connect(t, e.limited)
	for _, tool := range []string{"kb.ingest_summary", "kb.manage_timeline", "kb.audit_log", "kb.list_approvals", "kb.manage_agents"} {
		res := call(t, cs, tool, map[string]any{"action": "get_timeline", "project": "p"})
		if !res.IsError || !strings.Contains(text(res), "denied") {
			t.Errorf("%s should be denied: %s", tool, text(res))
		}
	}
	res := call(t, cs, "kb.decide_approval", map[string]any{"approval_id": "x", "decision": "approve"})
	if !res.IsError || !strings.Contains(text(res), "denied") {
		t.Errorf("decide must be denied: %s", text(res))
	}
	entries, _ := e.gate.Gateway.ListAudit(context.Background(), "", 50)
	for _, en := range entries {
		if en.Decision != "deny" || en.ResultStatus != "denied" {
			t.Errorf("audit row: %+v", en)
		}
	}
	if len(entries) != 6 {
		t.Errorf("one audit row per call, got %d", len(entries))
	}
}

func TestGateApprovalFlowExecutesExactlyOnce(t *testing.T) {
	e := newGateEnv(t)
	limited := e.connect(t, e.limited)
	admin := e.connect(t, e.operator)

	res := call(t, limited, "kb.manage_identity", createActorArgs)
	if res.IsError {
		t.Fatalf("pending is not an error: %s", text(res))
	}
	sc, _ := res.StructuredContent.(map[string]any)
	id, _ := sc["approval_id"].(string)
	if sc["status"] != "pending_approval" || id == "" {
		t.Fatalf("expected pending_approval result, got %v", res.StructuredContent)
	}
	if e.actors.saves.Load() != 0 {
		t.Fatal("parked call must not execute")
	}

	// The requester cannot approve its own call (it has no admin grant).
	if r := call(t, limited, "kb.decide_approval", map[string]any{"approval_id": id, "decision": "approve"}); !r.IsError {
		t.Error("requester must not decide")
	}
	if e.actors.saves.Load() != 0 {
		t.Fatal("executed without admin approval")
	}

	listed := call(t, admin, "kb.list_approvals", map[string]any{"status": "pending"})
	if listed.IsError || !strings.Contains(text(listed), id) {
		t.Fatalf("list: %s", text(listed))
	}
	if strings.Contains(text(listed), "super-secret-arg") {
		t.Error("stored approval args must not contain the token argument")
	}

	// Approvals are decided by a human principal, never through MCP.
	if r := call(t, admin, "kb.decide_approval", map[string]any{"approval_id": id, "decision": "approve"}); !r.IsError {
		t.Error("kb.decide_approval must not exist on MCP")
	}
	if e.actors.saves.Load() != 0 {
		t.Fatal("executed without a human decision")
	}
	if _, err := e.gate.Gateway.Decide(context.Background(), e.human, id, true); err != nil || e.actors.saves.Load() != 1 {
		t.Fatalf("approve: %v saves=%d", err, e.actors.saves.Load())
	}
	if _, err := e.gate.Gateway.Decide(context.Background(), e.human, id, true); err == nil {
		t.Error("second approval must fail")
	}
	if e.actors.saves.Load() != 1 {
		t.Fatalf("executed %d times, want exactly once", e.actors.saves.Load())
	}
	a, _ := e.store.Approvals().FindByID(context.Background(), id)
	if a.Status != domain.ApprovalApproved || a.ResultStatus != "ok" || a.DecidedBy == "" {
		t.Fatalf("approval: %+v", a)
	}

	audit := call(t, admin, "kb.audit_log", map[string]any{"limit": 100})
	if audit.IsError {
		t.Fatalf("audit: %s", text(audit))
	}
	if strings.Contains(text(audit), "super-secret-arg") || strings.Contains(text(audit), "boot-token") {
		t.Error("audit log leaks secrets")
	}
	var pending, approved bool
	entries, _ := e.gate.Gateway.ListAudit(context.Background(), "", 100)
	for _, en := range entries {
		pending = pending || (en.Decision == "approve" && en.ResultStatus == "pending" && en.ApprovalID == id)
		approved = approved || (en.Decision == "approved" && en.ResultStatus == "ok" && en.ApprovalID == id)
	}
	if !pending || !approved {
		t.Errorf("audit missing pending=%v approved=%v: %+v", pending, approved, entries)
	}
}

func TestGateDenyDecisionNeverExecutes(t *testing.T) {
	e := newGateEnv(t)
	limited, admin := e.connect(t, e.limited), e.connect(t, e.operator)
	res := call(t, limited, "kb.manage_identity", createActorArgs)
	id := res.StructuredContent.(map[string]any)["approval_id"].(string)
	_ = admin
	if _, err := e.gate.Gateway.Decide(context.Background(), e.human, id, false); err != nil {
		t.Fatal(err)
	}
	if e.actors.saves.Load() != 0 {
		t.Fatal("denied approval executed")
	}
}

func TestGateAdminCapabilityCannotBeQueued(t *testing.T) {
	e := newGateEnv(t)
	_, token, _ := e.gate.Agents.Create(context.Background(), "wannabe", []domain.Grant{{Pattern: policy.CapAuditRead, Tier: domain.TierApprove}})
	res := call(t, e.connect(t, token), "kb.audit_log", map[string]any{})
	if !res.IsError || !strings.Contains(text(res), "cannot be queued") {
		t.Fatalf("got %s", text(res))
	}
}

func TestGateManageAgentsViaMCP(t *testing.T) {
	e := newGateEnv(t)
	admin := e.connect(t, e.operator)
	res := call(t, admin, "kb.manage_agents", map[string]any{"action": "create", "name": "ha-bot", "grants": []any{map[string]any{"pattern": "kb.search:read", "tier": "allow"}}})
	if res.IsError {
		t.Fatal(text(res))
	}
	token, _ := res.StructuredContent.(map[string]any)["token"].(string)
	bot := e.connect(t, token)
	if r := call(t, bot, "kb.manage_identity", createActorArgs); !r.IsError {
		t.Error("new agent has no identity grant")
	}
	for _, args := range []map[string]any{
		{"action": "create", "name": "x", "grants": []any{map[string]any{"pattern": "BAD", "tier": "allow"}}},
		{"action": "revoke"},
		{"action": "revoke", "agent_id": "nope"},
		{"action": "bogus"},
	} {
		if r := call(t, admin, "kb.manage_agents", args); !r.IsError {
			t.Errorf("%v should fail", args)
		}
	}
	list := call(t, admin, "kb.manage_agents", map[string]any{"action": "list"})
	if list.IsError || !strings.Contains(text(list), "ha-bot") || strings.Contains(text(list), token) {
		t.Fatalf("list: %s", text(list))
	}
	var id string
	agents, _ := e.gate.Agents.List(context.Background())
	for _, a := range agents {
		if a.Name == "ha-bot" {
			id = a.ID
		}
	}
	if r := call(t, admin, "kb.manage_agents", map[string]any{"action": "revoke", "agent_id": id}); r.IsError {
		t.Fatal(text(r))
	}
}

func TestGatedToolSchemasAreClientFriendly(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	st := memory.NewStore()
	gate := &Gate{Agents: services.NewAgentService(st.Agents(), "t"), Gateway: services.NewGatewayService(st.Approvals(), st.Audit())}
	idSvc := services.NewIdentityService(&mockActorRepo{}, &mockIdentityRepo{}, &mockGraphRepo{}, &mockOpRepo{})
	server := mcpServerFactory(config.Config{AgentToken: "t"}, logger, nil, nil, idSvc, nil, WithGate(gate))(nil)
	ct, st2 := mcpsdk.NewInMemoryTransports()
	ctx := context.Background()
	ss, err := server.Connect(ctx, st2, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "t", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	res, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range res.Tools {
		names[tool.Name] = true
		raw, _ := json.Marshal(tool.InputSchema)
		var schema map[string]any
		_ = json.Unmarshal(raw, &schema)
		if tool.Description == "" {
			t.Errorf("%s: no description", tool.Name)
		}
		checkSchema(t, tool.Name, "", schema)
	}
	for _, want := range []string{"kb.list_approvals", "kb.audit_log"} {
		if !names[want] {
			t.Errorf("missing tool %s", want)
		}
	}
	// Deciding approvals is human-only and REST-only.
	if names["kb.decide_approval"] {
		t.Error("kb.decide_approval must not be exposed over MCP")
	}
	// A call with no authenticated agent in context is denied (fail closed).
	r, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: "kb.search", Arguments: map[string]any{"query": "x"}})
	if err != nil || !r.IsError {
		t.Errorf("unauthenticated call must be denied: %v %v", r, err)
	}
}

func TestCapabilityFor(t *testing.T) {
	cases := []struct {
		tool string
		args map[string]any
		want string
	}{
		{"kb.search", nil, "kb.search:read"},
		{"kb.ingest_summary", nil, "kb.ingest:write"},
		{"kb.manage_timeline", map[string]any{"action": "get_timeline"}, "kb.timeline:read"},
		{"kb.manage_timeline", map[string]any{"action": "record_event"}, "kb.timeline:write"},
		{"kb.manage_identity", nil, "kb.identity:write"},
		{"kb.list_approvals", nil, policy.CapApprovalsRead},
		{"kb.decide_approval", nil, "unmapped.kb.decide_approval"},
		{"kb.audit_log", nil, policy.CapAuditRead},
		{"kb.manage_agents", nil, policy.CapAgentsManage},
		{"evil.tool", nil, "unmapped.evil.tool"},
	}
	for _, c := range cases {
		if got := capabilityFor(c.tool, c.args); got != c.want {
			t.Errorf("%s: got %s want %s", c.tool, got, c.want)
		}
	}
	if d := policy.Evaluate(&domain.Agent{Status: domain.AgentActive, Grants: []domain.Grant{{Pattern: "kb.*", Tier: domain.TierAllow}}}, "unmapped.evil.tool", nil); d.Effect != policy.Deny {
		t.Error("kb.* must not cover unmapped tools")
	}
}
