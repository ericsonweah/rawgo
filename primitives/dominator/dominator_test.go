package dominator

import "testing"

func TestLengauerTarjanDominatorsAndSSAPhiPlacement(t *testing.T) {
	// Classic Appel / Cytron 7-block CFG with diamond + natural loop:
	// 0 (Entry) -> 1
	// 1 (Loop Header) -> 2, 5
	// 2 (Branch) -> 3, 4
	// 3 -> 5
	// 4 -> 5
	// 5 (Join & Latch) -> 1 (Back-edge), 6 (Exit)
	req := AnalyzeRequest{
		NumVertices: 7,
		EntryVertex: 0,
		Edges: []CFGEdge{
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
		VariableDefSets: map[string][]int{
			"x": {0, 3}, // defined at Entry (0) and Then-branch (3) -> requires phi at 5 and loop header 1
			"y": {3, 4}, // defined in both arms of diamond -> requires phi at 5 and 1
		},
	}

	res, err := AnalyzeDominatorsAndSSA(req)
	if err != nil {
		t.Fatalf("AnalyzeDominatorsAndSSA failed: %v", err)
	}
	if !res.DominatorTreeCrossVerified || !res.StrictDominancePathVerified || !res.SSAPhiPlacementMinimalVerified {
		t.Fatalf("expected all Lengauer-Tarjan & SSA invariants verified, got %+v", res)
	}
	if res.ImmediateDominators[5] != 1 || res.ImmediateDominators[6] != 5 {
		t.Fatalf("expected idom(5)=1 and idom(6)=5, got %+v", res.ImmediateDominators)
	}
	if len(res.SSAPhiNodes["x"]) != 2 || res.SSAPhiNodes["x"][0] != 1 || res.SSAPhiNodes["x"][1] != 5 {
		t.Fatalf("expected SSA phi nodes for x at [1, 5], got %v", res.SSAPhiNodes["x"])
	}
	if len(res.NaturalBackEdges) != 1 || res.NaturalBackEdges[0].From != 5 || res.NaturalBackEdges[0].To != 1 {
		t.Fatalf("expected natural loop back-edge 5->1, got %+v", res.NaturalBackEdges)
	}
}
