package graph

import (
	"math"
	"testing"
)

func TestComputeChuLiuEdmondsArborescenceInGraph(t *testing.T) {
	arcs := []DirectedArborescenceArc{
		{From: 0, To: 1, Weight: 10},
		{From: 0, To: 2, Weight: 12},
		{From: 0, To: 4, Weight: 15},
		{From: 1, To: 2, Weight: 2},
		{From: 2, To: 3, Weight: 3},
		{From: 3, To: 1, Weight: 1},
		{From: 3, To: 4, Weight: 4},
		{From: 4, To: 5, Weight: 2},
		{From: 5, To: 3, Weight: 1},
		{From: 2, To: 5, Weight: 6},
		{From: 4, To: 1, Weight: 5},
	}
	rep, err := ComputeChuLiuEdmondsArborescence(6, 0, arcs)
	if err != nil {
		t.Fatalf("ComputeChuLiuEdmondsArborescence failed: %v", err)
	}
	if !rep.SpanningArborescenceVerified || !rep.FulkersonStrongDualityVerified || math.Abs(rep.TotalWeight-21.0) > 1e-12 {
		t.Fatalf("unexpected Chu-Liu report: %+v", rep)
	}
}
