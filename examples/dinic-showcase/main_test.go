package main

import "testing"

func TestDinicShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !res.CapacityBoundsVerified || !res.FlowConservationVerified || !res.NoAugmentingPathVerified || !res.MaxFlowMinCutStrongDualityVerified {
		t.Fatalf("expected all Dinic certificates verified, got %+v", res)
	}
}
