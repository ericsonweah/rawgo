package analyzer

import "testing"

func TestComputeCFGDominatorTreeAndSSACompanion(t *testing.T) {
	rep, err := ComputeCFGDominatorTreeAndSSA(
		7,
		0,
		[]DominatorCFGEdge{
			{From: 0, To: 1},
			{From: 1, To: 2},
			{From: 1, To: 5},
			{From: 2, To: 3},
			{From: 2, To: 4},
			{From: 3, To: 5},
			{From: 4, To: 5},
			{From: 5, To: 1},
			{From: 5, To: 6},
		},
		map[string][]int{"x": {0, 3}},
	)
	if err != nil {
		t.Fatalf("ComputeCFGDominatorTreeAndSSA failed: %v", err)
	}
	if !rep.DominatorTreeCrossVerified || !rep.StrictDominancePathVerified || !rep.SSAPhiPlacementMinimalVerified {
		t.Fatalf("unexpected companion report: %+v", rep)
	}
}
