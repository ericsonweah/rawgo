package main

import "testing"

func TestYenShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if len(res.SimplePaths) != 6 || len(res.WalkPaths) != 6 {
		t.Fatalf("unexpected path counts: %+v", res)
	}
	if !res.LoopFreeSimpleVerified || !res.MonotoneCostVerified || !res.SidetrackTelescopingVerified || !res.ExhaustiveOracleVerified {
		t.Fatalf("verification certificates failed: %+v", res)
	}
}
