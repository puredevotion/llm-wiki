package rest

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"llm-wiki/apps/backend/internal/config"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/policy"
	"llm-wiki/apps/backend/internal/services"
	"llm-wiki/apps/backend/internal/storage/memory"
)

type agentEnv struct {
	h        http.Handler
	gateway  *services.GatewayService
	agents   *services.AgentService
	limited  string
	operator string
}

func newAgentEnv(t *testing.T) *agentEnv {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	st := memory.NewStore()
	agents := services.NewAgentService(st.Agents(), "boot", services.WithHumanToken("owner"))
	gw := services.NewGatewayService(st.Approvals(), st.Audit())
	s := NewServer(config.Config{AgentToken: "boot"}, logger, nil, nil, nil, nil, nil, nil).WithAgents(agents, gw)
	owner, _ := agents.Authenticate(context.Background(), "owner")
	_, tok, err := agents.Create(context.Background(), owner, services.NewAgent{Name: "limited", Grants: []domain.Grant{{Pattern: "kb.search:read", Tier: domain.TierAllow}}})
	if err != nil {
		t.Fatal(err)
	}
	var admin []domain.Grant
	for _, c := range policy.AdminCapabilities() {
		admin = append(admin, domain.Grant{Pattern: c, Tier: domain.TierAllow})
	}
	// A machine holding every admin capability: still not a human.
	_, optok, err := agents.Create(context.Background(), owner, services.NewAgent{Name: "operator", Grants: admin})
	if err != nil {
		t.Fatal(err)
	}
	return &agentEnv{h: s.Handler(), gateway: gw, agents: agents, limited: tok, operator: optok}
}

func (e *agentEnv) do(method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func TestAgentRoutesAuth(t *testing.T) {
	e := newAgentEnv(t)
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/v1/approvals"}, {"GET", "/api/v1/audit"}, {"POST", "/api/v1/approvals/x/decision"},
	} {
		if r := e.do(c.method, c.path, "", `{}`); r.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without token: %d", c.method, c.path, r.Code)
		}
		if r := e.do(c.method, c.path, "wrong", `{}`); r.Code != http.StatusUnauthorized {
			t.Errorf("%s %s wrong token: %d", c.method, c.path, r.Code)
		}
		if r := e.do(c.method, c.path, e.limited, `{}`); r.Code != http.StatusForbidden {
			t.Errorf("%s %s without admin grant: %d", c.method, c.path, r.Code)
		}
		// kb.* (bootstrap admin) never reaches the admin namespace.
		if r := e.do(c.method, c.path, "boot", `{}`); r.Code != http.StatusForbidden {
			t.Errorf("%s %s with kb.* only: %d", c.method, c.path, r.Code)
		}
	}
}

func TestApprovalsAndAuditREST(t *testing.T) {
	e := newAgentEnv(t)
	ctx := context.Background()
	requester, _ := e.agents.Authenticate(ctx, e.limited)
	a, err := e.gateway.Park(ctx, requester, "kb.search", "kb.search:read", json.RawMessage(`{"query":""}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = e.gateway.Record(ctx, &domain.AuditEntry{AgentID: requester.ID, Tool: "kb.search", Decision: "allow", ResultStatus: "ok"})

	r := e.do("GET", "/api/v1/approvals?status=pending&limit=5", e.operator, "")
	var list []domain.Approval
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &list) != nil || len(list) != 1 || list[0].ID != a.ID {
		t.Fatalf("list: %d %s", r.Code, r.Body)
	}
	r = e.do("GET", "/api/v1/audit?agent_id="+requester.ID, e.operator, "")
	var entries []domain.AuditEntry
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &entries) != nil || len(entries) != 1 {
		t.Fatalf("audit: %d %s", r.Code, r.Body)
	}
	if r := e.do("GET", "/api/v1/audit?agent_id=nobody", e.operator, ""); strings.TrimSpace(r.Body.String()) != "[]" {
		t.Errorf("empty audit must be []: %s", r.Body)
	}

	for _, body := range []string{``, `{`, `{"decision":"maybe"}`} {
		if r := e.do("POST", "/api/v1/approvals/"+a.ID+"/decision", "owner", body); r.Code != http.StatusBadRequest {
			t.Errorf("body %q: %d", body, r.Code)
		}
	}
	// A machine agent holding admin.approvals:decide still cannot decide.
	if r := e.do("POST", "/api/v1/approvals/"+a.ID+"/decision", e.operator, `{"decision":"approve"}`); r.Code != http.StatusForbidden {
		t.Errorf("machine decider must be forbidden: %d %s", r.Code, r.Body)
	}
	if r := e.do("POST", "/api/v1/approvals/missing/decision", "owner", `{"decision":"approve"}`); r.Code != http.StatusNotFound {
		t.Errorf("missing: %d", r.Code)
	}
	r = e.do("POST", "/api/v1/approvals/"+a.ID+"/decision", "owner", `{"decision":"approve"}`)
	var got domain.Approval
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &got) != nil || got.Status != domain.ApprovalApproved || got.DecidedBy != services.HumanBootstrapID {
		t.Fatalf("approve: %d %s", r.Code, r.Body)
	}
	if r := e.do("POST", "/api/v1/approvals/"+a.ID+"/decision", "owner", `{"decision":"approve"}`); r.Code != http.StatusConflict {
		t.Errorf("re-decide must conflict: %d", r.Code)
	}
}

func TestSelfApprovalForbiddenREST(t *testing.T) {
	e := newAgentEnv(t)
	owner, _ := e.agents.Authenticate(context.Background(), "owner")
	// Park a request owned by the deciding human itself.
	a, _ := e.gateway.Park(context.Background(), owner, "t", "c", nil)
	if r := e.do("POST", "/api/v1/approvals/"+a.ID+"/decision", "owner", `{"decision":"approve"}`); r.Code != http.StatusForbidden {
		t.Errorf("self approval: %d", r.Code)
	}
}

func TestAgentRoutesAbsentWithoutAgents(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := NewServer(config.Config{AgentToken: "boot"}, logger, nil, nil, nil, nil, nil, nil).Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/approvals", nil))
	if rec.Code == 200 {
		t.Error("approvals endpoint must not exist without agents configured")
	}
}

func TestAgentManagementREST(t *testing.T) {
	e := newAgentEnv(t)
	routes := []struct{ method, path, body string }{
		{"GET", "/api/v1/agents", ""},
		{"POST", "/api/v1/agents", `{"name":"x","grants":[]}`},
		{"POST", "/api/v1/agents/whatever/revoke", ""},
	}
	for _, c := range routes {
		if r := e.do(c.method, c.path, "", c.body); r.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without token: %d", c.method, c.path, r.Code)
		}
		// Machines never manage agents, not even with admin.agents:manage.
		for _, tok := range []string{"boot", e.limited, e.operator} {
			if r := e.do(c.method, c.path, tok, c.body); r.Code != http.StatusForbidden {
				t.Errorf("%s %s machine %s: %d", c.method, c.path, tok, r.Code)
			}
		}
	}

	r := e.do("POST", "/api/v1/agents", "owner", `{"name":"ha-bot","grants":[{"pattern":"kb.search:read","tier":"allow"}]}`)
	var created struct {
		Agent domain.Agent `json:"agent"`
		Token string       `json:"token"`
	}
	if r.Code != http.StatusCreated || json.Unmarshal(r.Body.Bytes(), &created) != nil || created.Token == "" {
		t.Fatalf("create: %d %s", r.Code, r.Body)
	}
	if created.Agent.CreatedBy != services.HumanBootstrapID || created.Agent.Kind != domain.AgentMachine {
		t.Errorf("created agent: %+v", created.Agent)
	}
	if a, _ := e.agents.Authenticate(context.Background(), created.Token); a == nil || a.Name != "ha-bot" {
		t.Fatal("new token must authenticate")
	}

	for body, want := range map[string]int{
		`{`:                            http.StatusBadRequest,
		`{"name":"","grants":[]}`:      http.StatusBadRequest,
		`{"name":"admin","grants":[]}`: http.StatusBadRequest,
		`{"name":"x","grants":[{"pattern":"BAD","tier":"allow"}]}`: http.StatusBadRequest,
		`{"name":"x","kind":"robot"}`:                              http.StatusBadRequest,
		// The owner holds kb.*, the existing connector namespaces and the admin
		// namespace, not "*" or connectors that do not exist yet.
		`{"name":"x","grants":[{"pattern":"*","tier":"allow"}]}`:                 http.StatusForbidden,
		`{"name":"x","grants":[{"pattern":"ha.service_call","tier":"approve"}]}`: http.StatusForbidden,
	} {
		if r := e.do("POST", "/api/v1/agents", "owner", body); r.Code != want {
			t.Errorf("create %s: %d want %d (%s)", body, r.Code, want, r.Body)
		}
	}

	r = e.do("GET", "/api/v1/agents", "owner", "")
	if r.Code != 200 || !strings.Contains(r.Body.String(), "ha-bot") || strings.Contains(r.Body.String(), created.Token) || strings.Contains(r.Body.String(), "token_hash") {
		t.Fatalf("list: %d %s", r.Code, r.Body)
	}

	if r := e.do("POST", "/api/v1/agents/missing/revoke", "owner", ""); r.Code != http.StatusNotFound {
		t.Errorf("revoke missing: %d", r.Code)
	}
	if r := e.do("POST", "/api/v1/agents/admin/revoke", "owner", ""); r.Code != http.StatusBadRequest {
		t.Errorf("revoke bootstrap: %d", r.Code)
	}
	if r := e.do("POST", "/api/v1/agents/"+created.Agent.ID+"/revoke", "owner", ""); r.Code != http.StatusOK {
		t.Fatalf("revoke: %d %s", r.Code, r.Body)
	}
	if a, _ := e.agents.Authenticate(context.Background(), created.Token); a != nil {
		t.Error("revoked token must not authenticate")
	}
}

// A requester revoked after parking never gets its call run.
func TestDecideRejectsRevokedRequesterREST(t *testing.T) {
	e := newAgentEnv(t)
	ctx := context.Background()
	requester, _ := e.agents.Authenticate(ctx, e.limited)
	a, _ := e.gateway.Park(ctx, requester, "kb.search", "kb.search:read", json.RawMessage(`{"query":""}`))
	owner, _ := e.agents.Authenticate(ctx, "owner")
	if err := e.agents.Revoke(ctx, owner, requester.ID); err != nil {
		t.Fatal(err)
	}
	if r := e.do("POST", "/api/v1/approvals/"+a.ID+"/decision", "owner", `{"decision":"approve"}`); r.Code != http.StatusConflict {
		t.Errorf("revoked requester: %d %s", r.Code, r.Body)
	}
}

// An approved send refused by its rate limit is a 409 that says it is pending again.
func TestDecideRateLimitedIsConflictREST(t *testing.T) {
	e := newAgentEnv(t)
	ctx := context.Background()
	e.gateway.SetExecutor(func(context.Context, *domain.Approval) string { return services.ResultRateLimited })
	requester, _ := e.agents.Authenticate(ctx, e.limited)
	a, _ := e.gateway.Park(ctx, requester, "kb.search", "kb.search:read", json.RawMessage(`{"query":""}`))
	r := e.do("POST", "/api/v1/approvals/"+a.ID+"/decision", "owner", `{"decision":"approve"}`)
	if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "pending again") {
		t.Fatalf("rate limited: %d %s", r.Code, r.Body)
	}
}

// A stored capability that does not match the tool call is refused (409), never run.
func TestDecideRelabelledApprovalIsConflictREST(t *testing.T) {
	e := newAgentEnv(t)
	ctx := context.Background()
	runs := 0
	e.gateway.SetExecutor(func(context.Context, *domain.Approval) string { runs++; return "ok" })
	requester, _ := e.agents.Authenticate(ctx, e.limited)
	a, _ := e.gateway.Park(ctx, requester, "kb.ingest_summary", "kb.search:read", json.RawMessage(`{"query":"x"}`))
	r := e.do("POST", "/api/v1/approvals/"+a.ID+"/decision", "owner", `{"decision":"approve"}`)
	if r.Code != http.StatusConflict || runs != 0 {
		t.Fatalf("relabelled: %d %s runs=%d", r.Code, r.Body, runs)
	}
}
