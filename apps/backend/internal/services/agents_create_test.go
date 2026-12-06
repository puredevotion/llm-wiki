package services

import (
	"context"
	"errors"
	"testing"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/policy"
	"llm-wiki/apps/backend/internal/storage/memory"
)

func grant(p string, t domain.Tier) domain.Grant { return domain.Grant{Pattern: p, Tier: t} }

func human(grants ...domain.Grant) *domain.Agent {
	return &domain.Agent{ID: "hum", Name: "hum", Kind: domain.AgentHuman, Status: domain.AgentActive,
		Grants: append([]domain.Grant{grant(policy.CapAgentsManage, domain.TierAllow)}, grants...)}
}

func TestCreateRequiresHumanAgentManager(t *testing.T) {
	ctx := context.Background()
	svc := NewAgentService(memory.NewStore().Agents(), "boot")
	machine := &domain.Agent{ID: "m", Kind: domain.AgentMachine, Status: domain.AgentActive,
		Grants: []domain.Grant{grant(policy.CapAgentsManage, domain.TierAllow), grant("kb.*", domain.TierAllow)}}
	noManage := &domain.Agent{ID: "h", Kind: domain.AgentHuman, Status: domain.AgentActive, Grants: []domain.Grant{grant("kb.*", domain.TierAllow)}}
	revoked := human(grant("kb.*", domain.TierAllow))
	revoked.Status = domain.AgentRevoked
	for name, creator := range map[string]*domain.Agent{"nil": nil, "machine": machine, "no manage grant": noManage, "revoked": revoked} {
		if _, _, err := svc.Create(ctx, creator, NewAgent{Name: "x", Grants: []domain.Grant{grant("kb.search:read", domain.TierAllow)}}); !errors.Is(err, ErrAgentAdminForbidden) {
			t.Errorf("%s creator must be forbidden, got %v", name, err)
		}
		if err := svc.Revoke(ctx, creator, "whatever"); !errors.Is(err, ErrAgentAdminForbidden) {
			t.Errorf("%s must not revoke, got %v", name, err)
		}
	}
}

func TestCreateRecordsCreatorAndKind(t *testing.T) {
	ctx := context.Background()
	st := memory.NewStore()
	svc := NewAgentService(st.Agents(), "boot")
	creator := human(grant("kb.search:read", domain.TierAllow))
	a, token, err := svc.Create(ctx, creator, NewAgent{Name: "reader", Grants: []domain.Grant{grant("kb.search:read", domain.TierAllow)}})
	if err != nil || token == "" {
		t.Fatal(err)
	}
	stored, _ := st.Agents().FindByID(ctx, a.ID)
	if stored.CreatedBy != "hum" || stored.Kind != domain.AgentMachine {
		t.Fatalf("stored: %+v", stored)
	}
	h, _, err := svc.Create(ctx, creator, NewAgent{Name: "partner", Kind: domain.AgentHuman})
	if err != nil || h.Kind != domain.AgentHuman {
		t.Fatalf("human create: %+v %v", h, err)
	}
	if _, _, err := svc.Create(ctx, creator, NewAgent{Name: "robot", Kind: "robot"}); err == nil {
		t.Error("unknown kind must fail")
	}
	if err := svc.Revoke(ctx, creator, a.ID); err != nil {
		t.Fatal(err)
	}
}

// A creator can never hand out a capability it does not itself hold at allow
// tier. Deny grants only restrict, so they are always accepted.
func TestCreateNeverExceedsCreatorGrants(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name    string
		creator *domain.Agent
		grant   domain.Grant
		ok      bool
	}{
		{"exact held", human(grant("kb.search:read", domain.TierAllow)), grant("kb.search:read", domain.TierAllow), true},
		{"approve of held", human(grant("kb.search:read", domain.TierAllow)), grant("kb.search:read", domain.TierApprove), true},
		{"deny always ok", human(), grant("gmail.send", domain.TierDeny), true},
		{"not held", human(grant("kb.search:read", domain.TierAllow)), grant("kb.ingest:write", domain.TierAllow), false},
		{"not held approve", human(grant("kb.search:read", domain.TierAllow)), grant("kb.ingest:write", domain.TierApprove), false},
		{"wider wildcard", human(grant("kb.search:read", domain.TierAllow)), grant("kb.*", domain.TierAllow), false},
		{"star", human(grant("kb.*", domain.TierAllow)), grant("*", domain.TierAllow), false},
		{"suffix wildcard", human(grant("kb.*", domain.TierAllow)), grant("*:read", domain.TierAllow), false},
		{"same wildcard", human(grant("kb.*", domain.TierAllow)), grant("kb.*", domain.TierAllow), true},
		{"narrower wildcard", human(grant("kb.*", domain.TierAllow)), grant("kb.search:*", domain.TierAllow), true},
		{"covered exact", human(grant("kb.*", domain.TierAllow)), grant("kb.ingest:write", domain.TierAllow), true},
		{"held only at approve", human(grant("kb.*", domain.TierApprove)), grant("kb.search:read", domain.TierAllow), false},
		{"carved out by deny", human(grant("kb.*", domain.TierAllow), grant("kb.ingest:write", domain.TierDeny)), grant("kb.ingest:write", domain.TierAllow), false},
		{"wildcard over a deny", human(grant("kb.*", domain.TierAllow), grant("kb.ingest:write", domain.TierDeny)), grant("kb.*", domain.TierAllow), false},
		{"wildcard over an approve", human(grant("kb.*", domain.TierAllow), grant("kb.ingest:write", domain.TierApprove)), grant("kb.*", domain.TierAllow), false},
		{"wildcard beside a deny", human(grant("kb.*", domain.TierAllow), grant("kb.ingest:write", domain.TierDeny)), grant("kb.search:*", domain.TierAllow), true},
		{"admin held exactly", human(), grant(policy.CapAgentsManage, domain.TierAllow), true},
		{"admin not held", human(), grant(policy.CapApprovalsDecide, domain.TierAllow), false},
		{"question mark wildcard", human(grant("kb.*", domain.TierAllow)), grant("kb.?", domain.TierAllow), false},
	}
	for _, c := range cases {
		svc := NewAgentService(memory.NewStore().Agents(), "boot")
		_, _, err := svc.Create(ctx, c.creator, NewAgent{Name: "n", Grants: []domain.Grant{c.grant}})
		if c.ok && err != nil {
			t.Errorf("%s: want ok, got %v", c.name, err)
		}
		if !c.ok && !errors.Is(err, ErrGrantExceedsCreator) {
			t.Errorf("%s: want ErrGrantExceedsCreator, got %v", c.name, err)
		}
	}
}
