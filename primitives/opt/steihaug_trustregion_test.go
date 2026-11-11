package opt

import "testing"

func TestMinimizeSteihaugTrustRegionEscapesExactSaddle(t *testing.T) {
	eval := func(x []float64) float64 {
		var s float64
		for i, xi := range x {
			s += 0.25*xi*xi*xi*xi - 0.5*xi*xi - 0.04*xi*xi*xi
			if i+1 < len(x) {
				d := xi - x[i+1]
				s += 0.1 * d * d
			}
		}
		return s
	}
	grad := func(x []float64) []float64 {
		g := make([]float64, len(x))
		for i, xi := range x {
			g[i] += xi*xi*xi - xi - 0.12*xi*xi
			if i+1 < len(x) {
				d := 0.2 * (xi - x[i+1])
				g[i] += d
				g[i+1] -= d
			}
		}
		return g
	}
	rep, err := MinimizeSteihaugTrustRegion(eval, grad, []float64{0, 0, 0, 0}, 0.5, 1e-11, 200)
	if err != nil {
		t.Fatalf("MinimizeSteihaugTrustRegion failed: %v", err)
	}
	if rep.NegativeCurvatureEscapes < 1 || !rep.TrustRegionBoundVerified || !rep.FirstOrderStationaryVerified || !rep.SecondOrderCurvatureVerified {
		t.Fatalf("unexpected Steihaug report: %+v", rep)
	}
}
