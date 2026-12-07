package services

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/policy"
	"llm-wiki/apps/backend/internal/storage/memory"
)

func TestBootstrapAgentIsMachine(t *testing.T) {
	svc := NewAgentService(memory.NewStore().Agents(), "boot")
	a, _ := svc.Authenticate(context.Background(), "boot")
	if a == nil || a.Kind != domain.AgentMachine || a.IsHuman() {
		t.Fatalf("bootstrap admin must be a machine: %+v", a)
	}
}

func TestHumanBootstrap(t *testing.T) {
	ctx := context.Background()
	svc := NewAgentService(memory.NewStore().Agents(), "boot", WithHumanToken("owner-secret"))
	h, err := svc.Authenticate(ctx, "owner-secret")
	if err != nil || h == nil {
		t.Fatalf("human bootstrap must authenticate: %v", err)
	}
	if h.ID != HumanBootstrapID || !h.IsHuman() {
		t.Fatalf("human bootstrap: %+v", h)
	}
	for _, c := range policy.AdminCapabilities() {
		if d := policy.Evaluate(h, c, nil); d.Effect != policy.Allow {
			t.Errorf("human bootstrap must hold %s: %s", c, d.Reason)
		}
	}
	// kb.* and the connector namespaces let the owner delegate them (a creator
	// can only hand out what it holds) and use the REST read endpoints.
	if d := policy.Evaluate(h, "kb.search:read", nil); d.Effect != policy.Allow {
		t.Errorf("human bootstrap must hold kb.*: %s", d.Reason)
	}
	if d := policy.Evaluate(h, "ha.service_call", nil); d.Effect != policy.Deny {
		t.Errorf("human bootstrap must not hold capabilities of connectors that do not exist: %s", d.Reason)
	}
	// The owner can delegate every mail, calendar and messaging capability, at allow or approve.
	for _, c := range []string{"gmail.read", "gmail.draft", "gmail.send", "calendar.read", "calendar.write", "calendar.delete",
		"signal.read", "signal.send", "whatsapp.read", "whatsapp.send", "gmail.*", "calendar.*"} {
		for _, tier := range []domain.Tier{domain.TierAllow, domain.TierApprove} {
			if _, _, err := svc.Create(ctx, h, NewAgent{Name: "d-" + strings.NewReplacer(".", "-", "*", "all").Replace(c) + "-" + string(tier), Grants: []domain.Grant{{Pattern: c, Tier: tier}}}); err != nil {
				t.Errorf("owner must be able to delegate %s at %s: %v", c, tier, err)
			}
		}
	}
	list, _ := svc.List(ctx)
	var seen bool
	for _, a := range list {
		seen = seen || a.ID == HumanBootstrapID
	}
	if !seen {
		t.Error("human bootstrap must be listed")
	}
	if err := svc.Revoke(ctx, h, HumanBootstrapID); err == nil {
		t.Error("human bootstrap cannot be revoked here")
	}
	if _, _, err := svc.Create(ctx, h, NewAgent{Name: HumanBootstrapID}); err == nil {
		t.Error("human bootstrap name is reserved")
	}
}

func TestHumanBootstrapFailsClosed(t *testing.T) {
	ctx := context.Background()
	for _, tok := range []string{"", "boot"} {
		svc := NewAgentService(memory.NewStore().Agents(), "boot", WithHumanToken(tok))
		if a, _ := svc.Authenticate(ctx, tok); a != nil && a.IsHuman() {
			t.Errorf("token %q must not produce a human agent", tok)
		}
		list, _ := svc.List(ctx)
		for _, a := range list {
			if a.ID == HumanBootstrapID {
				t.Errorf("token %q must not register the human bootstrap", tok)
			}
		}
	}
}

func TestOnlyHumansDecideApprovals(t *testing.T) {
	g, _, _ := newGateway(t)
	ctx := context.Background()
	a, _ := g.Park(ctx, requester, "t", "c", json.RawMessage(`{}`))
	machine := &domain.Agent{ID: "bot", Status: domain.AgentActive, Kind: domain.AgentMachine}
	if _, err := g.Decide(ctx, machine, a.ID, true); !errors.Is(err, ErrNotHuman) {
		t.Fatalf("machine decider must be rejected, got %v", err)
	}
	if _, err := g.Decide(ctx, nil, a.ID, true); !errors.Is(err, ErrNotHuman) {
		t.Fatalf("nil decider must be rejected, got %v", err)
	}
	got, err := g.Decide(ctx, admin, a.ID, false)
	if err != nil || got.Status != domain.ApprovalDenied {
		t.Fatalf("human decider: %+v %v", got, err)
	}
}
