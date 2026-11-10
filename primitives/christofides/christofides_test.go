package christofides

import (
	"math"
	"testing"
)

func TestSolveMetricTSPChristofidesAndHeldKarp(t *testing.T) {
	// 8-point regular/perturbed metric instance where optimal tour is perimeter
	pts := []Point2D{
		{X: 0, Y: 0},
		{X: 2, Y: 0},
		{X: 4, Y: 0},
		{X: 4, Y: 2},
		{X: 4, Y: 4},
		{X: 2, Y: 4},
		{X: 0, Y: 4},
		{X: 0, Y: 2},
	}
	res, err := SolveMetricTSP(TSPRequest{Points: pts, HeldKarpSteps: 80})
	if err != nil {
		t.Fatalf("SolveMetricTSP failed: %v", err)
	}
	if !res.MetricTriangleInequality || !res.ValidHamiltonianPermutation || !res.ThreeHalvesBoundVerified {
		t.Fatalf("expected valid metric Christofides result, got %+v", res)
	}
	if len(res.OddDegreeVertices)%2 != 0 {
		t.Fatalf("expected even number of odd-degree MST vertices, got %d", len(res.OddDegreeVertices))
	}
	// Exact perimeter of 4x4 square is 16.0
	if math.Abs(res.TwoOptCost-16.0) > 1e-6 {
		t.Fatalf("expected optimal 2-Opt tour cost 16.0 on 4x4 square perimeter, got %v", res.TwoOptCost)
	}
	if res.HeldKarpLowerBound > res.TwoOptCost+1e-6 {
		t.Fatalf("expected Held-Karp lower bound <= tour cost, got LB=%v > Cost=%v", res.HeldKarpLowerBound, res.TwoOptCost)
	}
}
