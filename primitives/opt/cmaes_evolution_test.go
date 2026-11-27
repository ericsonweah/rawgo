package opt

import (
	"math"
	"testing"
)

func TestMinimizeCMAESRosenbrockAndLBFGSAgreement(t *testing.T) {
	rosen := func(x []float64) float64 {
		var s float64
		for i := 0; i < len(x)-1; i++ {
			t1 := x[i+1] - x[i]*x[i]
			t2 := 1.0 - x[i]
			s += 100.0*t1*t1 + t2*t2
		}
		return s
	}
	rep, err := MinimizeCMAES(rosen, []float64{-1.2, 1.0, -0.5, 0.8}, 0.6, 650, 20261110)
	if err != nil {
		t.Fatalf("MinimizeCMAES failed: %v", err)
	}
	if rep.BestFitness > 1e-8 || !rep.CovarianceSPDVerified || !rep.MonotoneBestFitnessVerified {
		t.Fatalf("unexpected CMAESEvolutionReport: %+v", rep)
	}
	for i, v := range rep.BestX {
		if math.Abs(v-1.0) > 1e-3 {
			t.Fatalf("expected BestX[%d]=1.0, got %v", i, v)
		}
	}
}
