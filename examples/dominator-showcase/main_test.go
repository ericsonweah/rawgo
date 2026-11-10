package main

import "testing"

func TestDominatorShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !res.DominatorTreeCrossVerified || !res.StrictDominancePathVerified || !res.SSAPhiPlacementMinimalVerified {
		t.Fatalf("unexpected showcase result: %+v", res)
	}
}
