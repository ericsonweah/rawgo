package matching

import "testing"

func TestEdmondsBlossomGeneralMatchingAndHopcroftKarpKonigCover(t *testing.T) {
	// 1. General non-bipartite graph with odd 5-cycle (blossom) 0-1-2-3-4-0 plus stem 4-5
	edges := []Edge{
		{U: 0, V: 1},
		{U: 1, V: 2},
		{U: 2, V: 3},
		{U: 3, V: 4},
		{U: 4, V: 0},
		{U: 4, V: 5},
	}
	blossomRes, err := SolveEdmondsBlossomMatching(6, edges)
	if err != nil {
		t.Fatalf("SolveEdmondsBlossomMatching failed: %v", err)
	}
	if !blossomRes.IsPerfect || blossomRes.Cardinality != 3 {
		t.Fatalf("expected perfect matching of size 3 on 5-cycle+pendant, got %+v", blossomRes)
	}

	// 2. Hopcroft-Karp bipartite matching & Kőnig duality |M*| == |C*|
	bipEdges := []Edge{
		{U: 0, V: 0}, {U: 0, V: 1},
		{U: 1, V: 1},
		{U: 2, V: 1}, {U: 2, V: 2},
		{U: 3, V: 2},
	}
	bipRes, err := SolveHopcroftKarpBipartite(4, 3, bipEdges)
	if err != nil {
		t.Fatalf("SolveHopcroftKarpBipartite failed: %v", err)
	}
	if bipRes.Cardinality != 3 || bipRes.KonigCoverSize != bipRes.Cardinality {
		t.Fatalf("expected Kőnig duality |M*| == |C*| == 3, got %+v", bipRes)
	}
}
