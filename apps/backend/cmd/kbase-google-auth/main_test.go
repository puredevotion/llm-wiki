package main

import "testing"

func TestChallengeIsPKCES256(t *testing.T) {
	// RFC 7636 appendix B test vector.
	if got := challenge("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"); got != "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" {
		t.Fatalf("challenge = %s", got)
	}
	if a, b := randomString(16), randomString(16); a == b || len(a) < 16 {
		t.Fatal("randomString must be random and long enough")
	}
}
