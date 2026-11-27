package treewidth

import "testing"

func TestTreeDecompositionRunningIntersectionAndExactFPTMWIS(t *testing.T) {
	// Outerplanar/series-parallel graph (treewidth <= 2) on 6 vertices:
	// Two triangles (0,1,2) and (2,3,4) plus pendant (4,5)
	edges := []Edge{
		{U: 0, V: 1}, {U: 1, V: 2}, {U: 0, V: 2},
		{U: 2, V: 3}, {U: 3, V: 4}, {U: 2, V: 4},
		{U: 4, V: 5},
	}
	weights := []float64{10, 25, 30, 20, 15, 40}

	td, err := BuildTreeDecomposition(6, edges)
	if err != nil {
		t.Fatalf("BuildTreeDecomposition failed: %v", err)
	}
	if !td.ValidRunningIntersection {
		t.Fatalf("expected valid Running Intersection Property, got %+v", td)
	}
	if td.Width != 2 {
		t.Fatalf("expected treewidth 2 for series-parallel graph, got %d", td.Width)
	}

	mwis, err := SolveExactMWISOnTreeDecomposition(td, edges, weights)
	if err != nil {
		t.Fatalf("SolveExactMWISOnTreeDecomposition failed: %v", err)
	}
	// Optimal independent set: {1 (25), 3 (20), 5 (40)} => total 85.0
	if !mwis.IsIndependent || mwis.TotalWeight != 85.0 {
		t.Fatalf("expected optimal MWIS weight 85.0 ({1,3,5}), got %+v", mwis)
	}
}
