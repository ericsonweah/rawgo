package blossom

import (
	"math"
	"testing"
)

func TestWeightedBlossomStrongDualityAndPetersenGraph(t *testing.T) {
	// 1. Canonical Weighted Blossom Benchmark (exercises odd-blossom shrinking, rotation & LP strong duality)
	n, edges := BuildWeightedBlossomBenchmark()
	res, err := SolveMatching(MatchingRequest{
		NumVertices: n,
		Edges:       edges,
		Weighted:    true,
	})
	if err != nil {
		t.Fatalf("SolveMatching weighted benchmark failed: %v", err)
	}
	// Optimal matching: {0,1} (10) + {2,3} (9) + {4,5} (9) + {6,7} (10) = 38.0!
	if res.Cardinality != 4 || math.Abs(res.TotalWeight-38.0) > 1e-7 {
		t.Fatalf("expected cardinality=4 and weight=38.0, got card=%d weight=%v (%+v)", res.Cardinality, res.TotalWeight, res.MatchedEdges)
	}
	if !res.ValidMatchingVerified || !res.NoAugmentingPathVerified || !res.TutteBergeVerified || !res.DualFeasibilityVerified || !res.StrongDualityVerified {
		t.Fatalf("expected all formal Blossom certificates true, got %+v", res)
	}

	// 2. Odd Triangle K_3 with active odd-blossom dual z_B > 0!
	triRes, err := SolveMatching(MatchingRequest{
		NumVertices: 3,
		Weighted:    true,
		Edges: []Edge{
			{U: 0, V: 1, Weight: 6.0},
			{U: 1, V: 2, Weight: 6.0},
			{U: 0, V: 2, Weight: 6.0},
		},
	})
	if err != nil {
		t.Fatalf("K_3 SolveMatching failed: %v", err)
	}
	if triRes.Cardinality != 1 || math.Abs(triRes.TotalWeight-6.0) > 1e-9 || len(triRes.ActiveOddBlossoms) != 1 {
		t.Fatalf("expected K_3 weight=6.0 with 1 active odd blossom z_B=6.0, got %+v", triRes)
	}
	if !triRes.DualFeasibilityVerified || !triRes.StrongDualityVerified || !triRes.TutteBergeVerified {
		t.Fatalf("expected K_3 certificates true, got %+v", triRes)
	}

	// 3. Petersen Graph (10 vertices, 15 edges, non-bipartite cubic graph -> perfect matching of size 5)
	petersenEdges := []Edge{
		// Outer pentagon 0-1-2-3-4-0
		{U: 0, V: 1}, {U: 1, V: 2}, {U: 2, V: 3}, {U: 3, V: 4}, {U: 4, V: 0},
		// Spokes 0-5, 1-6, 2-7, 3-8, 4-9
		{U: 0, V: 5}, {U: 1, V: 6}, {U: 2, V: 7}, {U: 3, V: 8}, {U: 4, V: 9},
		// Inner pentagram 5-7-9-6-8-5
		{U: 5, V: 7}, {U: 7, V: 9}, {U: 9, V: 6}, {U: 6, V: 8}, {U: 8, V: 5},
	}
	petRes, err := SolveMatching(MatchingRequest{
		NumVertices: 10,
		Edges:       petersenEdges,
	})
	if err != nil {
		t.Fatalf("Petersen SolveMatching failed: %v", err)
	}
	if petRes.Cardinality != 5 || !petRes.IsPerfect || !petRes.TutteBergeVerified || !petRes.StrongDualityVerified {
		t.Fatalf("expected Petersen perfect matching of size 5, got %+v", petRes)
	}

	// 4. Deficient Graph exercising non-trivial Gallai-Edmonds Barrier A(G) != empty:
	// Hub vertex 0 connected to three disjoint K_3 triangles {1,2,3}, {4,5,6}, {7,8,9} (10 vertices total).
	// Removing A(G)={0} leaves 3 odd components -> o(G \ A) - |A| = 3 - 1 = 2 -> |M*| = (10 - 2)/2 = 4!
	defEdges := []Edge{
		{U: 0, V: 1}, {U: 1, V: 2}, {U: 2, V: 3}, {U: 1, V: 3},
		{U: 0, V: 4}, {U: 4, V: 5}, {U: 5, V: 6}, {U: 4, V: 6},
		{U: 0, V: 7}, {U: 7, V: 8}, {U: 8, V: 9}, {U: 7, V: 9},
	}
	defRes, err := SolveMatching(MatchingRequest{
		NumVertices: 10,
		Edges:       defEdges,
	})
	if err != nil {
		t.Fatalf("deficient graph SolveMatching failed: %v", err)
	}
	if defRes.Cardinality != 4 || defRes.TutteBergeUpperBound != 4 || len(defRes.GallaiBarrierA) != 1 || defRes.GallaiBarrierA[0] != 0 || !defRes.TutteBergeVerified {
		t.Fatalf("expected Gallai-Edmonds barrier A={0} and Tutte-Berge bound=4, got %+v", defRes)
	}

	// 5. Negative / boundary check
	if _, err := SolveMatching(MatchingRequest{NumVertices: 0}); err == nil {
		t.Fatalf("expected error on non-positive NumVertices")
	}
}
