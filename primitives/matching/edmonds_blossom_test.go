package matching

import (
	"math"
	"testing"
)

func TestSolveWeightedEdmondsBlossomStrongDuality(t *testing.T) {
	edges := []WeightedMatchingEdge{
		{U: 0, V: 1, Weight: 10}, {U: 1, V: 2, Weight: 10}, {U: 0, V: 2, Weight: 10},
		{U: 5, V: 6, Weight: 10}, {U: 6, V: 7, Weight: 10}, {U: 5, V: 7, Weight: 10},
		{U: 2, V: 3, Weight: 9}, {U: 3, V: 4, Weight: 4}, {U: 4, V: 5, Weight: 9},
		{U: 1, V: 4, Weight: 6.5}, {U: 3, V: 6, Weight: 6.5},
	}
	rep, err := SolveWeightedEdmondsBlossom(8, edges, false)
	if err != nil {
		t.Fatalf("SolveWeightedEdmondsBlossom failed: %v", err)
	}
	if rep.Cardinality != 4 || math.Abs(rep.TotalWeight-38.0) > 1e-7 || !rep.DualFeasibilityVerified || !rep.StrongDualityVerified || !rep.TutteBergeVerified {
		t.Fatalf("unexpected weighted blossom report: %+v", rep)
	}
}
