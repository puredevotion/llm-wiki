package services

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/storage/memory"
)

// At execution time the requester is reloaded and the policy re-evaluated:
// a revoked agent, or one that lost the grant, never gets its call run.
func TestDecideRechecksRequesterPolicy(t *testing.T) {
	ctx := context.Background()
	cases := map[string]func(st *memory.Store, svc *AgentService, id string){
		"revoked": func(st *memory.Store, svc *AgentService, id string) {
			_, _ = st.Agents().SetStatus(ctx, id, domain.AgentRevoked)
		},
		"grant now deny": func(st *memory.Store, svc *AgentService, id string) {
			a, _ := st.Agents().FindByID(ctx, id)
			a.Grants = []domain.Grant{{Pattern: "kb.identity:write", Tier: domain.TierDeny}}
			_ = st.Agents().Save(ctx, a)
		},
		"grant removed": func(st *memory.Store, svc *AgentService, id string) {
			a, _ := st.Agents().FindByID(ctx, id)
			a.Grants = nil
			_ = st.Agents().Save(ctx, a)
		},
	}
	for name, mutate := range cases {
		st := memory.NewStore()
		svc := NewAgentService(st.Agents(), "boot")
		g := NewGatewayService(st.Approvals(), st.Audit())
		g.SetAgentLookup(svc.Lookup)
		runs := 0
		g.SetExecutor(func(context.Context, *domain.Approval) string { runs++; return "ok" })
		req, _, err := svc.Create(ctx, human(grant("kb.*", domain.TierAllow)), NewAgent{Name: "bot", Grants: []domain.Grant{{Pattern: "kb.identity:write", Tier: domain.TierApprove}}})
		if err != nil {
			t.Fatal(err)
		}
		a, _ := g.Park(ctx, req, "kb.manage_identity", "kb.identity:write", json.RawMessage(`{}`))
		mutate(st, svc, req.ID)
		if _, err := g.Decide(ctx, admin, a.ID, true); !errors.Is(err, ErrRequesterNotAuthorized) {
			t.Errorf("%s: want ErrRequesterNotAuthorized, got %v", name, err)
		}
		if runs != 0 {
			t.Errorf("%s: call executed", name)
		}
		got, _ := st.Approvals().FindByID(ctx, a.ID)
		if got.Status != domain.ApprovalDenied {
			t.Errorf("%s: approval must end denied, got %s", name, got.Status)
		}
		logs, _ := g.ListAudit(ctx, req.ID, 10)
		var recorded bool
		for _, l := range logs {
			recorded = recorded || (l.ApprovalID == a.ID && l.Decision == "denied")
		}
		if !recorded {
			t.Errorf("%s: rejection must be audited: %+v", name, logs)
		}
	}
}

func TestDecideStillRunsWhenRequesterUnchanged(t *testing.T) {
	ctx := context.Background()
	st := memory.NewStore()
	svc := NewAgentService(st.Agents(), "boot")
	g := NewGatewayService(st.Approvals(), st.Audit())
	g.SetAgentLookup(svc.Lookup)
	runs := 0
	g.SetExecutor(func(context.Context, *domain.Approval) string { runs++; return "ok" })
	req, _, _ := svc.Create(ctx, human(grant("kb.*", domain.TierAllow)), NewAgent{Name: "bot", Grants: []domain.Grant{{Pattern: "kb.identity:write", Tier: domain.TierApprove}}})
	a, _ := g.Park(ctx, req, "kb.manage_identity", "kb.identity:write", json.RawMessage(`{}`))
	if _, err := g.Decide(ctx, admin, a.ID, true); err != nil || runs != 1 {
		t.Fatalf("approve: %v runs=%d", err, runs)
	}
}

// Without a way to reload the requester, approving fails closed.
func TestDecideWithoutLookupFailsClosed(t *testing.T) {
	ctx := context.Background()
	st := memory.NewStore()
	g := NewGatewayService(st.Approvals(), st.Audit())
	runs := 0
	g.SetExecutor(func(context.Context, *domain.Approval) string { runs++; return "ok" })
	a, _ := g.Park(ctx, requester, "t", "c", nil)
	if _, err := g.Decide(ctx, admin, a.ID, true); !errors.Is(err, ErrRequesterNotAuthorized) || runs != 0 {
		t.Fatalf("got %v runs=%d", err, runs)
	}
}

func TestLookupResolvesBootstrapAgents(t *testing.T) {
	ctx := context.Background()
	svc := NewAgentService(memory.NewStore().Agents(), "boot", WithHumanToken("own"))
	for _, id := range []string{BootstrapAgentID, HumanBootstrapID} {
		if a, err := svc.Lookup(ctx, id); err != nil || a == nil || a.ID != id {
			t.Errorf("lookup %s: %+v %v", id, a, err)
		}
	}
	if a, _ := svc.Lookup(ctx, "missing"); a != nil {
		t.Error("missing agent")
	}
	none := NewAgentService(memory.NewStore().Agents(), "")
	if a, _ := none.Lookup(ctx, BootstrapAgentID); a != nil {
		t.Error("unconfigured bootstrap must not resolve")
	}
	if a, _ := none.Lookup(ctx, HumanBootstrapID); a != nil {
		t.Error("unconfigured human must not resolve")
	}
}
