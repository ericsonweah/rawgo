package graph

import "testing"

func TestAnalyzeTarjanSCCAndBiconnectivity(t *testing.T) {
	dir := [][2]int{
		{0, 1}, {1, 2}, {2, 0},
		{2, 3},
		{3, 4}, {4, 3},
	}
	undir := [][2]int{
		{0, 1}, {1, 2}, {2, 0},
		{2, 3}, {3, 4},
	}
	rep, err := AnalyzeTarjanSCCAndBiconnectivity(5, dir, undir)
	if err != nil {
		t.Fatalf("AnalyzeTarjanSCCAndBiconnectivity failed: %v", err)
	}
	if rep.SCCCount != 2 || !rep.CondensationDAGVerified || !rep.ArticulationDeletionVerified || !rep.BridgeDeletionVerified {
		t.Fatalf("unexpected Tarjan report: %+v", rep)
	}
}
