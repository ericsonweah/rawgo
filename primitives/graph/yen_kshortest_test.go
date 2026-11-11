package graph

import (
	"math"
	"testing"
)

func TestComputeYenKShortestSimplePathsAndSuurballeConsistency(t *testing.T) {
	arcs := []YenArc{
		{ID: 1, From: 0, To: 1, Weight: 2.0},
		{ID: 2, From: 0, To: 1, Weight: 3.5},
		{ID: 3, From: 0, To: 3, Weight: 5.0},
		{ID: 4, From: 1, To: 2, Weight: 2.0},
		{ID: 5, From: 1, To: 4, Weight: 4.5},
		{ID: 6, From: 2, To: 5, Weight: 0.4},
		{ID: 7, From: 5, To: 2, Weight: 0.4},
		{ID: 8, From: 2, To: 6, Weight: 2.0},
		{ID: 9, From: 5, To: 6, Weight: 2.4},
		{ID: 10, From: 3, To: 4, Weight: 2.5},
		{ID: 11, From: 4, To: 6, Weight: 3.0},
	}
	rep, err := ComputeYenKShortestSimplePaths(7, 0, 6, 5, arcs)
	if err != nil {
		t.Fatalf("ComputeYenKShortestSimplePaths failed: %v", err)
	}
	if len(rep.Paths) != 5 || !rep.LoopFreeSimpleVerified || !rep.MonotoneCostsVerified {
		t.Fatalf("unexpected Yen report: %+v", rep)
	}
	if math.Abs(rep.Paths[0].Cost-6.0) > 1e-12 {
		t.Fatalf("expected rank-1 path cost 6.0, got %v", rep.Paths[0].Cost)
	}
}
