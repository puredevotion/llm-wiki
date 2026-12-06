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
	_, tok, err := agents.Create(context.Background(), "limited", []domain.Grant{{Pattern: "kb.search:read", Tier: domain.TierAllow}})
	if err != nil {
		t.Fatal(err)
	}
	var admin []domain.Grant
	for _, c := range policy.AdminCapabilities() {
		admin = append(admin, domain.Grant{Pattern: c, Tier: domain.TierAllow})
	}
	_, optok, err := agents.Create(context.Background(), "operator", admin)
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
	requester := &domain.Agent{ID: "req", Status: domain.AgentActive}
	a, err := e.gateway.Park(ctx, requester, "kb.manage_identity", "kb.identity:write", json.RawMessage(`{"action":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = e.gateway.Record(ctx, &domain.AuditEntry{AgentID: "req", Tool: "kb.search", Decision: "allow", ResultStatus: "ok"})

	r := e.do("GET", "/api/v1/approvals?status=pending&limit=5", e.operator, "")
	var list []domain.Approval
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &list) != nil || len(list) != 1 || list[0].ID != a.ID {
		t.Fatalf("list: %d %s", r.Code, r.Body)
	}
	r = e.do("GET", "/api/v1/audit?agent_id=req", e.operator, "")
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
