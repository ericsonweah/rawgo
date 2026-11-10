package graph

import "testing"

func TestComputeGraphGlobalMinCutStoerWagner(t *testing.T) {
	capMat := [][]int64{
		{0, 5, 5, 0, 0, 0},
		{5, 0, 5, 2, 0, 0},
		{5, 5, 0, 0, 1, 0},
		{0, 2, 0, 0, 5, 5},
		{0, 0, 1, 5, 0, 5},
		{0, 0, 0, 5, 5, 0},
	}
	rep, err := ComputeGraphGlobalMinCutStoerWagner(capMat)
	if err != nil {
		t.Fatalf("ComputeGraphGlobalMinCutStoerWagner failed: %v", err)
	}
	if rep.GlobalMinCutWeight != 3 {
		t.Fatalf("expected global min cut weight = 3, got %d", rep.GlobalMinCutWeight)
	}
	if !rep.PhaseCountVerified || !rep.CutPartitionEqualityVerified || !rep.BruteForceCutMatchVerified {
		t.Fatalf("expected Stoer-Wagner graph invariants verified, got %+v", rep)
	}
}
