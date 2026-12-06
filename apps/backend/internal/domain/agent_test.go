package domain

import "testing"

func TestTierValid(t *testing.T) {
	for _, ok := range []Tier{TierAllow, TierApprove, TierDeny} {
		if !ok.Valid() {
			t.Errorf("%s should be valid", ok)
		}
	}
	if Tier("maybe").Valid() || Tier("").Valid() {
		t.Error("unknown tiers must be invalid")
	}
}

func TestAgentIsHuman(t *testing.T) {
	if (&Agent{Kind: AgentHuman}).IsHuman() != true {
		t.Error("human")
	}
	for _, a := range []*Agent{nil, {}, {Kind: AgentMachine}, {Kind: "robot"}} {
		if a.IsHuman() {
			t.Errorf("%+v must not be human", a)
		}
	}
	if !AgentHuman.Valid() || !AgentMachine.Valid() || AgentKind("x").Valid() || AgentKind("").Valid() {
		t.Error("kind validity")
	}
}
