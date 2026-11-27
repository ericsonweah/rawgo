package fem

import (
	"math"
	"testing"
)

func TestIntegrateGaussKronrodG7K15Companion(t *testing.T) {
	rep, err := IntegrateGaussKronrodG7K15(func(x float64) float64 {
		d := 20.0 * (x - 0.37)
		return math.Sqrt(x) + math.Cos(24.0*math.Pi*x) + 20.0/(1.0+d*d)
	}, 0.0, 1.0, 1e-10, 1e-10, 1024)
	if err != nil {
		t.Fatalf("IntegrateGaussKronrodG7K15 failed: %v", err)
	}
	exact := 2.0/3.0 + math.Atan(12.6) + math.Atan(7.4)
	if !rep.KronrodAdaptiveToleranceVerified || math.Abs(rep.Integral-exact) > 1e-10 {
		t.Fatalf("unexpected Gauss-Kronrod companion result: got %.15f want %.15f rep=%+v", rep.Integral, exact, rep)
	}
}
