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

func TestAdminCapabilitiesLiveInAdminNamespace(t *testing.T) {
	for _, c := range AdminCapabilities() {
		if !IsAdminCapability(c) || c[:len(AdminNamespace)] != AdminNamespace {
			t.Errorf("%s must be in the %s namespace", c, AdminNamespace)
		}
	}
	if len(AdminCapabilities()) != 6 {
		t.Fatalf("want 6 admin capabilities, got %v", AdminCapabilities())
	}
	if IsAdminCapability("kb.search:read") {
		t.Error("kb capability is not admin")
	}
}

// Wildcards never reach the admin namespace: only an exact grant does.
func TestWildcardsNeverMatchAdminCapabilities(t *testing.T) {
	for _, c := range AdminCapabilities() {
		for _, p := range []string{"*", "kb.*", "*:read", "admin.*", "admin.*:*", "*.*", "admin.approvals:*", "?dmin.*", "admin.audit:rea?"} {
			if d := Evaluate(agent(g(p, domain.TierAllow)), c, nil); d.Effect != Deny {
				t.Errorf("pattern %q must not grant %s: %s", p, c, d.Reason)
			}
			if d := Evaluate(agent(g(p, domain.TierApprove)), c, nil); d.Effect != Deny {
				t.Errorf("pattern %q (approve) must not reach %s: %s", p, c, d.Reason)
			}
		}
		if d := Evaluate(agent(g(c, domain.TierAllow)), c, nil); d.Effect != Allow {
			t.Errorf("exact grant must allow %s: %s", c, d.Reason)
		}
		if d := Evaluate(agent(g(c, domain.TierAllow), g("*", domain.TierDeny)), c, nil); d.Effect != Allow {
			t.Errorf("a wildcard deny does not reach %s either: %s", c, d.Reason)
		}
		if d := Evaluate(agent(g(c, domain.TierAllow), g(c, domain.TierDeny)), c, nil); d.Effect != Deny {
			t.Errorf("exact deny still wins for %s", c)
		}
	}
	// The kb namespace still works with wildcards.
	if d := Evaluate(agent(g("kb.*", domain.TierAllow)), "kb.search:read", nil); d.Effect != Allow {
		t.Error("kb.* must still allow kb capabilities")
	}
}

func TestValidatePatternRejectsAdminWildcards(t *testing.T) {
	for _, bad := range []string{"admin.*", "admin.approvals:*", "admin.audit:rea?"} {
		if err := ValidatePattern(bad); err == nil {
			t.Errorf("%q must be rejected: admin grants are exact names", bad)
		}
	}
	for _, c := range AdminCapabilities() {
		if err := ValidatePattern(c); err != nil {
			t.Errorf("%q must be valid: %v", c, err)
		}
	}
}

func TestEffectString(t *testing.T) {
	if Allow.String() != "allow" || Approve.String() != "approve" || Deny.String() != "deny" {
		t.Error("effect strings")
	}
}

func TestWorkspaceCapabilityAndFloor(t *testing.T) {
	if WorkspaceCapability("kb.mail", "send") != CapGmailSend || WorkspaceCapability("kb.calendar", "delete") != CapCalendarDelete ||
		WorkspaceCapability("kb.mail", "x") != "unmapped.kb.mail" {
		t.Fatal("capability mapping")
	}
	allow := Decision{Effect: Allow}
	if Floor(allow, CapGmailSend, nil).Effect != Approve || Floor(allow, CapCalendarWrite, map[string]any{"action": "update"}).Effect != Approve {
		t.Fatal("floor must lift send and update to approve")
	}
	if Floor(allow, CapCalendarWrite, map[string]any{"action": "create"}).Effect != Allow || Floor(Decision{Effect: Deny}, CapGmailSend, nil).Effect != Deny {
		t.Fatal("floor must not touch create or deny")
	}
}

// Outbound messages to third parties are never sent without a human, whatever
// the grant tier.
func TestFloorLiftsOutboundMessagesToApprove(t *testing.T) {
	allow := Decision{Effect: Allow}
	for _, c := range []string{CapSignalSend, CapWhatsAppSend} {
		if Floor(allow, c, map[string]any{"action": "send"}).Effect != Approve {
			t.Errorf("%s at allow must be lifted to approve", c)
		}
		if Floor(Decision{Effect: Deny}, c, nil).Effect != Deny {
			t.Errorf("%s deny must stay deny", c)
		}
	}
	for _, c := range []string{"signal.read", "whatsapp.read"} {
		if Floor(allow, c, nil).Effect != Allow {
			t.Errorf("%s must stay allow", c)
		}
	}
}

// Connector reads are reads too: the gate and the activity feed treat them like the ":read" class.
func TestIsReadCapability(t *testing.T) {
	for _, c := range []string{"kb.search:read", "admin.audit:read", CapGmailRead, CapCalendarRead, "signal.read", "whatsapp.read"} {
		if !IsReadCapability(c) {
			t.Errorf("%s must be a read", c)
		}
	}
	for _, c := range []string{"kb.tasks:write", CapGmailSend, CapGmailDraft, CapCalendarWrite, "signal.send", "whatsapp.send", "unmapped.x.read", "x.read"} {
		if IsReadCapability(c) {
			t.Errorf("%s must not be a read", c)
		}
	}
}
