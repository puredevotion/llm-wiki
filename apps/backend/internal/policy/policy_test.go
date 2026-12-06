package policy

import (
	"testing"

	"llm-wiki/apps/backend/internal/domain"
)

func agent(grants ...domain.Grant) *domain.Agent {
	return &domain.Agent{ID: "a1", Name: "a", Status: domain.AgentActive, Grants: grants}
}

func g(p string, t domain.Tier) domain.Grant { return domain.Grant{Pattern: p, Tier: t} }

func TestEvaluate(t *testing.T) {
	revoked := agent(g("*", domain.TierAllow))
	revoked.Status = domain.AgentRevoked
	cases := []struct {
		name  string
		agent *domain.Agent
		cap   string
		want  Effect
	}{
		{"nil agent", nil, "kb.search:read", Deny},
		{"revoked agent", revoked, "kb.search:read", Deny},
		{"no grants default deny", agent(), "kb.search:read", Deny},
		{"unknown capability default deny", agent(g("kb.search:read", domain.TierAllow)), "gmail.send", Deny},
		{"exact allow", agent(g("kb.search:read", domain.TierAllow)), "kb.search:read", Allow},
		{"glob allow", agent(g("kb.*", domain.TierAllow)), "kb.ingest:write", Allow},
		{"suffix glob", agent(g("*:read", domain.TierAllow)), "kb.search:read", Allow},
		{"suffix glob no match", agent(g("*:read", domain.TierAllow)), "kb.ingest:write", Deny},
		{"approve tier", agent(g("gmail.send", domain.TierApprove)), "gmail.send", Approve},
		{"deny beats allow", agent(g("gmail.*", domain.TierAllow), g("gmail.send", domain.TierDeny)), "gmail.send", Deny},
		{"deny beats approve", agent(g("*", domain.TierApprove), g("ha.config_write", domain.TierDeny)), "ha.config_write", Deny},
		{"approve beats allow", agent(g("*", domain.TierAllow), g("gmail.send", domain.TierApprove)), "gmail.send", Approve},
		{"order independent", agent(g("gmail.send", domain.TierDeny), g("gmail.*", domain.TierAllow)), "gmail.send", Deny},
		{"unknown tier ignored", agent(g("*", domain.Tier("bogus"))), "kb.search:read", Deny},
		{"bad pattern ignored", agent(g("[", domain.TierAllow)), "kb.search:read", Deny},
		{"empty capability", agent(g("*", domain.TierAllow)), "", Deny},
	}
	for _, c := range cases {
		got := Evaluate(c.agent, c.cap, nil)
		if got.Effect != c.want {
			t.Errorf("%s: got %s (%s) want %s", c.name, got.Effect, got.Reason, c.want)
		}
		if got.Reason == "" {
			t.Errorf("%s: reason must be set", c.name)
		}
	}
}

func TestValidatePattern(t *testing.T) {
	for _, ok := range []string{"kb.search:read", "kb.*", "*", "*:read", "ha.service_call", "gmail.send"} {
		if err := ValidatePattern(ok); err != nil {
			t.Errorf("%q should be valid: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "[", "KB.search", "kb search", "a/b", "kb.\n"} {
		if err := ValidatePattern(bad); err == nil {
			t.Errorf("%q should be invalid", bad)
		}
	}
}

func TestValidateGrants(t *testing.T) {
	if err := ValidateGrants([]domain.Grant{g("kb.*", domain.TierAllow)}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateGrants([]domain.Grant{g("kb.*", "x")}); err == nil {
		t.Error("bad tier must fail")
	}
	if err := ValidateGrants([]domain.Grant{g("", domain.TierAllow)}); err == nil {
		t.Error("bad pattern must fail")
	}
}

func TestEffectString(t *testing.T) {
	if Allow.String() != "allow" || Approve.String() != "approve" || Deny.String() != "deny" {
		t.Error("effect strings")
	}
}
