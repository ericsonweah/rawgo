package main

import "testing"

func TestLanczosShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !res.KrylovOrthonormalityVerified || !res.ThreeTermRelationVerified || !res.RitzResidualIdentityVerified || !res.SturmCountConsistencyVerified {
		t.Fatalf("expected all Lanczos certificates verified, got %+v", res)
	}
}
