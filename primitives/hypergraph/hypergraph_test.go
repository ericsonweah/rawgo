package hypergraph

import "testing"

func TestAnalyzeHypergraphBergeTransversalAndPropertyB(t *testing.T) {
	// Fano plane (7 vertices, 7 3-uniform lines):
	// Every pair of lines intersects in 1 point, minimal transversals are the 7 lines themselves (size 3),
	// and the Fano plane is the smallest 3-uniform hypergraph that does NOT have Property B (not 2-colorable)!
	fanoLines := [][]int{
		{0, 1, 3},
		{1, 2, 4},
		{2, 3, 5},
		{3, 4, 6},
		{4, 5, 0},
		{5, 6, 1},
		{6, 0, 2},
	}
	fano, err := AnalyzeHypergraph(Config{
		NumVertices: 7,
		Hyperedges:  fanoLines,
	})
	if err != nil {
		t.Fatalf("AnalyzeHypergraph Fano failed: %v", err)
	}
	if fano.MinHittingSetSize != 3 || len(fano.MinimalTransversals) != 7 {
		t.Fatalf("expected Fano plane to be self-dual (7 minimal transversals of size 3), got count=%d minSize=%d",
			len(fano.MinimalTransversals), fano.MinHittingSetSize)
	}
	if fano.HasPropertyB2Color {
		t.Fatalf("expected Fano plane NOT to be 2-colorable (chromatic number 3)")
	}
	if !fano.PairwiseIntersecting || fano.HasCommonVertex {
		t.Fatalf("expected Fano plane to be pairwise intersecting without a common vertex (non-Helly)")
	}

	// 2-colorable hypergraph
	propB, err := AnalyzeHypergraph(Config{
		NumVertices: 4,
		Hyperedges:  [][]int{{0, 1, 2}, {1, 2, 3}},
	})
	if err != nil {
		t.Fatalf("AnalyzeHypergraph propB failed: %v", err)
	}
	if !propB.HasPropertyB2Color || propB.MinHittingSetSize != 1 {
		t.Fatalf("expected 2-colorable hypergraph with min hitting set size 1, got %+v", propB)
	}
}
