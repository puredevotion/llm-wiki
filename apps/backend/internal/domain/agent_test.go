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
