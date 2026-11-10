package main

import "testing"

func TestTarjanShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !res.GabowSCCEquivalenceVerified || !res.CondensationDAGVerified || !res.ArticulationDeletionVerified || !res.BridgeDeletionVerified {
		t.Fatalf("expected all Tarjan certificates true, got %+v", res)
	}
}
