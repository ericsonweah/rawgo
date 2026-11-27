package opt

import (
	"math"
	"testing"
)

func TestMinimizeConstrainedSQPCurvedRosenbrock(t *testing.T) {
	rep, err := MinimizeConstrainedSQP(
		func(x []float64) float64 {
			t1 := 1.0 - x[0]
			t2 := x[1] - x[0]*x[0]
			return t1*t1 + 100.0*t2*t2
		},
		func(x []float64) []float64 {
			return []float64{x[0]*x[0] + x[1]*x[1] - 2.0}
		},
		func(x []float64) []float64 {
			return []float64{x[0] - 2.0*x[1] + 0.5}
		},
		[]float64{0.4, 1.4},
		1e-8,
		100,
	)
	if err != nil {
		t.Fatalf("MinimizeConstrainedSQP failed: %v", err)
	}
	if !rep.PrimalDualFeasibleVerified || !rep.KKTStationarityVerified ||
		math.Abs(rep.Solution[0]-1.0) > 1e-6 || math.Abs(rep.Solution[1]-1.0) > 1e-6 {
		t.Fatalf("unexpected SQP companion report: %+v", rep)
	}
}
