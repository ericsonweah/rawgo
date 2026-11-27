package matroid

import "testing"

func TestMatroidIntersectionRainbowSpanningTreeAndSubmodular(t *testing.T) {
	// 4 vertices (0..3); we want a Rainbow Spanning Tree (3 edges, at most 1 edge of each color 0, 1, 2)
	//Note that edges 0 and 1 share color 0, so a greedy choice of edge 0 might need augmenting-path exchange!
	edges := []ColoredEdge{
		{ID: 10, U: 0, V: 1, Color: 0, Weight: 10},
		{ID: 20, U: 1, V: 2, Color: 0, Weight: 9},
		{ID: 30, U: 0, V: 1, Color: 1, Weight: 8},
		{ID: 40, U: 2, V: 3, Color: 2, Weight: 7},
	}
	caps := map[int]int{0: 1, 1: 1, 2: 1}

	res, err := IntersectGraphicAndPartitionMatroids(4, edges, caps)
	if err != nil {
		t.Fatalf("IntersectGraphicAndPartitionMatroids failed: %v", err)
	}
	if !res.IsForest || res.Rank != 3 {
		t.Fatalf("expected rainbow spanning tree of rank 3, got %+v", res)
	}
	for c, cnt := range res.ColorCounts {
		if cnt > 1 {
			t.Fatalf("color %d exceeded capacity 1: %d", c, cnt)
		}
	}

	greedy, err := SolveRadoEdmondsGreedy(4, edges)
	if err != nil {
		t.Fatalf("SolveRadoEdmondsGreedy failed: %v", err)
	}
	// Maximum-weight spanning tree picks ID 10 (w=10), ID 20 (w=9), ID 40 (w=7) -> total 26
	if greedy.Rank != 3 || greedy.TotalWeight != 26.0 {
		t.Fatalf("expected greedy max spanning tree weight 26.0, got %+v", greedy)
	}

	sub, err := MaximizeSubmodularCoverage(
		[]float64{10, 10, 5, 5, 2},
		[][]int{{0, 1}, {1, 2, 3}, {3, 4}},
		2,
	)
	if err != nil {
		t.Fatalf("MaximizeSubmodularCoverage failed: %v", err)
	}
	if sub.TotalValue != 30.0 || sub.MarginalGains[0] < sub.MarginalGains[1] {
		t.Fatalf("expected diminishing returns and total value 30.0, got %+v", sub)
	}
}
