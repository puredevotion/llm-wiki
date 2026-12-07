package rest

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"llm-wiki/apps/backend/internal/config"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/policy"
	"llm-wiki/apps/backend/internal/services"
	"llm-wiki/apps/backend/internal/storage/memory"
)

type guardedRoute struct {
	method, path, body, capability string
}

// Every /api/v1 application route and the capability that guards it.
var guardedRoutes = []guardedRoute{
	{"POST", "/api/v1/sync/operations", `{"operations":[]}`, "kb.sync:write"},
	{"GET", "/api/v1/sync/changes", "", "kb.sync:read"},
	{"GET", "/api/v1/sync/bootstrap", "", "kb.sync:read"},
	{"GET", "/api/v1/graph", "", "kb.graph:read"},
	{"GET", "/api/v1/search?q=x", "", "kb.search:read"},
	{"GET", "/api/v1/zettels/z1", "", "kb.search:read"},
	{"GET", "/api/v1/timeline", "", "kb.timeline:read"},
	{"GET", "/api/v1/events/e1", "", "kb.timeline:read"},
	{"GET", "/api/v1/activity", "", "admin.activity:read"},
	{"GET", "/api/v1/actors", "", "kb.identity:read"},
	{"GET", "/api/v1/teams", "", "kb.identity:read"},
	{"GET", "/api/v1/organizations", "", "kb.identity:read"},
}

type flakyAudit struct {
	memory.Audit
	fail atomic.Bool
}

func (f *flakyAudit) Append(ctx context.Context, e *domain.AuditEntry) error {
	if f.fail.Load() {
		return errors.New("audit down")
	}
	return f.Audit.Append(ctx, e)
}

type guardEnv struct {
	h      http.Handler
	agents *services.AgentService
	gw     *services.GatewayService
	audit  *flakyAudit
	owner  *domain.Agent
}

func newGuardEnv(t *testing.T) *guardEnv {
	t.Helper()
	base, _, _, _ := setupServer()
	st := memory.NewStore()
	audit := &flakyAudit{Audit: st.Audit()}
	agents := services.NewAgentService(st.Agents(), "boot", services.WithHumanToken("owner"))
	gw := services.NewGatewayService(st.Approvals(), audit)
	base.WithAgents(agents, gw)
	owner, _ := agents.Authenticate(context.Background(), "owner")
	return &guardEnv{h: base.Handler(), agents: agents, gw: gw, audit: audit, owner: owner}
}

func (e *guardEnv) token(t *testing.T, name string, grants ...domain.Grant) string {
	t.Helper()
	_, tok, err := e.agents.Create(context.Background(), e.owner, services.NewAgent{Name: name, Grants: grants})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func serve(h http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAllAPIRoutesRequireCapability(t *testing.T) {
	e := newGuardEnv(t)
	nothing := e.token(t, "nothing", domain.Grant{Pattern: "gmail.read", Tier: domain.TierDeny})
	for _, r := range guardedRoutes {
		if rec := serve(e.h, r.method, r.path, "", r.body); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without token: %d", r.method, r.path, rec.Code)
		}
		if rec := serve(e.h, r.method, r.path, "wrong", r.body); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s wrong token: %d", r.method, r.path, rec.Code)
		}
		if rec := serve(e.h, r.method, r.path, nothing, r.body); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s without %s: %d", r.method, r.path, r.capability, rec.Code)
		}
		// Approve tier does not apply to REST: no parking, so forbidden.
		approver := e.token(t, "approve-"+strings.NewReplacer("/", "-", "?", "-", "=", "-").Replace(r.method+r.path), domain.Grant{Pattern: r.capability, Tier: domain.TierApprove})
		if rec := serve(e.h, r.method, r.path, approver, r.body); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s with approve tier: %d", r.method, r.path, rec.Code)
		}
		holder := e.token(t, "hold-"+strings.NewReplacer("/", "-", "?", "-", "=", "-").Replace(r.method+r.path), domain.Grant{Pattern: r.capability, Tier: domain.TierAllow})
		rec := serve(e.h, r.method, r.path, holder, r.body)
		if rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden {
			t.Errorf("%s %s with %s: %d %s", r.method, r.path, r.capability, rec.Code, rec.Body)
		}
	}
	// The bootstrap admin (kb.*) reaches every kb route.
	for _, r := range guardedRoutes {
		if policy.IsAdminCapability(r.capability) {
			continue // no wildcard grant reaches the admin namespace
		}
		if rec := serve(e.h, r.method, r.path, "boot", r.body); rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden {
			t.Errorf("%s %s as bootstrap admin: %d", r.method, r.path, rec.Code)
		}
	}
}

func TestOpenRoutesStayOpen(t *testing.T) {
	e := newGuardEnv(t)
	for _, p := range []string{"/", "/healthz"} {
		if rec := serve(e.h, "GET", p, "", ""); rec.Code != http.StatusOK {
			t.Errorf("%s must stay open: %d", p, rec.Code)
		}
	}
}

func TestAPIRoutesAreAudited(t *testing.T) {
	e := newGuardEnv(t)
	rec := serve(e.h, "POST", "/api/v1/sync/operations", "boot", `{"operations":[]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("sync: %d %s", rec.Code, rec.Body)
	}
	_ = serve(e.h, "GET", "/api/v1/actors", "", "") // unauthenticated: no agent, no row
	entries, _ := e.gw.ListAudit(context.Background(), "admin", 10)
	if len(entries) != 2 {
		t.Fatalf("want attempt + result rows, got %+v", entries)
	}
	for _, en := range entries {
		if en.Capability != "kb.sync:write" || en.Tool != "POST /api/v1/sync/operations" || en.Decision != "allow" {
			t.Errorf("row: %+v", en)
		}
	}
	if entries[0].ResultStatus != "ok" || entries[1].ResultStatus != "attempt" || entries[0].RequestID != entries[1].RequestID {
		t.Errorf("rows: %+v %+v", entries[0], entries[1])
	}
	// A forbidden call is audited as a denial.
	nothing := e.token(t, "nothing", domain.Grant{Pattern: "gmail.read", Tier: domain.TierDeny})
	_ = serve(e.h, "GET", "/api/v1/actors", nothing, "")
	all, _ := e.gw.ListAudit(context.Background(), "", 50)
	var denied bool
	for _, en := range all {
		denied = denied || (en.Capability == "kb.identity:read" && en.Decision == "deny" && en.ResultStatus == "denied")
	}
	if !denied {
		t.Errorf("forbidden call must be audited: %+v", all)
	}
}

func TestAPIWriteRefusedWhenAuditDown(t *testing.T) {
	e := newGuardEnv(t)
	e.audit.fail.Store(true)
	if rec := serve(e.h, "POST", "/api/v1/sync/operations", "boot", `{"operations":[]}`); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("write without audit must be refused: %d", rec.Code)
	}
	if rec := serve(e.h, "GET", "/api/v1/actors", "boot", ""); rec.Code != http.StatusOK {
		t.Errorf("read may proceed without audit: %d", rec.Code)
	}
}

// Without per-agent identities the API falls back to the single shared
// token and fails closed when none is configured.
func TestLegacyModeRequiresSharedToken(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	base, _, _, _ := setupServer()
	h := base.Handler()
	if rec := serve(h, "GET", "/api/v1/actors", "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("no token: %d", rec.Code)
	}
	if rec := serve(h, "GET", "/api/v1/actors", "nope", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("wrong token: %d", rec.Code)
	}
	if rec := serve(h, "GET", "/api/v1/actors", testToken, ""); rec.Code != http.StatusOK {
		t.Errorf("shared token: %d", rec.Code)
	}
	empty := NewServer(config.Config{}, logger, nil, nil, nil, nil, nil, nil).Handler()
	if rec := serve(empty, "GET", "/api/v1/actors", "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("no configured token must fail closed: %d", rec.Code)
	}
}

// A machine agent holding kb.* cannot overwrite or create a Home Assistant event through the sync
// endpoint (the next HA run would push it to the household calendar without approval).
func TestSyncOperationsRefuseHAEventsForAgents(t *testing.T) {
	e := newGuardEnv(t)
	body := `{"operations":[{"id":"op-ha","entity_kind":"event","entity_id":"evt_ha_abc","operation_type":"upsert","payload":{"title":"Plumber CANCELLED"}}]}`
	rec := serve(e.h, "POST", "/api/v1/sync/operations", "boot", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("sync: %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"rejected"`) {
		t.Fatalf("HA event op must be rejected: %s", rec.Body)
	}
}
