package gomoryhu

import "testing"

func TestBuildGomoryHuTreeAndAllPairsUltrametric(t *testing.T) {
	res, err := BuildGomoryHuTree(CutTreeRequest{
		NumVertices: 6,
		Edges: []Edge{
			{U: 0, V: 1, Capacity: 10},
			{U: 0, V: 2, Capacity: 8},
			{U: 1, V: 2, Capacity: 5},
			{U: 1, V: 3, Capacity: 4},
			{U: 2, V: 4, Capacity: 7},
			{U: 3, V: 4, Capacity: 6},
			{U: 3, V: 5, Capacity: 9},
			{U: 4, V: 5, Capacity: 11},
		},
	})
	if err != nil {
		t.Fatalf("BuildGomoryHuTree failed: %v", err)
	}
	if res.MaxFlowCallsUsed != 5 || res.BruteForcePairsCount != 15 {
		t.Fatalf("expected 5 max-flow calls vs 15 pairs, got %+v", res)
	}
	if !res.AllPairsCutExactMatchVerified || !res.UltrametricInequalityVerified {
		t.Fatalf("expected all-pairs min-cut exact match and ultrametric inequality verified, got %+v", res)
	}
	if res.GlobalMinCut != 11 {
		t.Fatalf("expected global min-cut 11 (separating {0,1,2} from {3,4,5} via edges (1,3)=4 + (2,4)=7 = 11), got %d", res.GlobalMinCut)
	}
}
