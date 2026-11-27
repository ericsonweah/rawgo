package graph

import (
	"math"
	"testing"
)

func TestComputeSuurballeDisjointPathsTrapNetwork(t *testing.T) {
	arcs := []SuurballeArc{
		{From: 0, To: 1, Weight: 1},
		{From: 1, To: 2, Weight: 1},
		{From: 2, To: 5, Weight: 1},
		{From: 0, To: 2, Weight: 4},
		{From: 1, To: 5, Weight: 4},
		{From: 0, To: 3, Weight: 6},
		{From: 3, To: 4, Weight: 6},
		{From: 4, To: 5, Weight: 6},
	}
	rep, err := ComputeSuurballeDisjointPaths(6, 0, 5, arcs, true)
	if err != nil {
		t.Fatalf("ComputeSuurballeDisjointPaths failed: %v", err)
	}
	if !rep.FoundPair || math.Abs(rep.TotalCost-10.0) > 1e-12 || !rep.DisjointnessVerified || !rep.PotentialTelescopingVerified {
		t.Fatalf("unexpected Suurballe report: %+v", rep)
	}
}
