package main

import "testing"

func TestStoerWagnerShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase error: %v", err)
	}
	if res.GlobalMinCutWeight != 4 || !res.PhaseCountVerified || !res.CutPartitionEqualityVerified || !res.BruteForceCutMatchVerified {
		t.Fatalf("expected Stoer-Wagner min cut = 4 and invariants verified, got %+v", res)
	}
}
