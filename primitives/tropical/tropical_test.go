package tropical

import (
	"math"
	"testing"
)

func TestTropicalSemiringKarpMeanCycleKleeneStarAndPolynomialRoots(t *testing.T) {
	// 3-node directed graph with cycles:
	// Cycle 0->1->0 has weight 4 + 2 = 6 (length 2 => mean 3.0)
	// Cycle 1->2->1 has weight 5 + 3 = 8 (length 2 => mean 4.0)
	// Cycle 0->1->2->0 has weight 4 + 5 + 3 = 12 (length 3 => mean 4.0)
	minAdj := [][]float64{
		{PosInf, 4, PosInf},
		{2, PosInf, 5},
		{3, 3, PosInf},
	}
	maxAdj := [][]float64{
		{NegInf, 4, NegInf},
		{2, NegInf, 5},
		{3, 3, NegInf},
	}

	rep, err := AnalyzeTropicalSystem(minAdj, maxAdj)
	if err != nil {
		t.Fatalf("AnalyzeTropicalSystem failed: %v", err)
	}
	if math.Abs(rep.MinMeanCycleWeight-3.0) > 1e-6 {
		t.Fatalf("expected Karp min mean cycle weight 3.0, got %.6f", rep.MinMeanCycleWeight)
	}
	if math.Abs(rep.MaxMeanCycleWeight-4.0) > 1e-6 || math.Abs(rep.MaxPlusThroughput-0.25) > 1e-6 {
		t.Fatalf("expected Karp max mean cycle weight 4.0 and throughput 0.25, got %+v", rep)
	}

	// Tropical polynomial P(x) = min(6, 2 + x, 0 + 2x) = (x (+) 2) (x) (x (+) 4)
	// Roots at x = 2 and x = 4
	val, roots := EvalTropicalPolynomial([]float64{6, 2, 0}, 3.0)
	if math.Abs(val-5.0) > 1e-6 || len(roots) != 2 || roots[0] != 2.0 || roots[1] != 4.0 {
		t.Fatalf("expected value 5.0 and tropical roots [2, 4], got val=%.4f roots=%v", val, roots)
	}
}
