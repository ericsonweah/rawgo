package graph

import (
	"math"
	"testing"
)

func TestComputeJohnsonAPSPNegativeEdges(t *testing.T) {
	arcs := []JohnsonWeightedArc{
		{From: 0, To: 1, Weight: 3},
		{From: 0, To: 2, Weight: 8},
		{From: 0, To: 4, Weight: -4},
		{From: 1, To: 3, Weight: 1},
		{From: 1, To: 4, Weight: 7},
		{From: 2, To: 1, Weight: 4},
		{From: 3, To: 0, Weight: 2},
		{From: 3, To: 2, Weight: -5},
		{From: 4, To: 3, Weight: 6},
		{From: 4, To: 5, Weight: -2},
		{From: 5, To: 2, Weight: 3},
	}
	rep, err := ComputeJohnsonAPSP(6, arcs)
	if err != nil {
		t.Fatalf("ComputeJohnsonAPSP failed: %v", err)
	}
	if rep.HasNegativeCycle || !rep.ReducedCostsNonNegativeVerified || !rep.FloydWarshallMatchVerified {
		t.Fatalf("unexpected JohnsonAPSPReport: %+v", rep)
	}
	if math.Abs(rep.Distances[0][2]-(-3.0)) > 1e-11 {
		t.Fatalf("expected d(0,2) = -3, got %g", rep.Distances[0][2])
	}
}
