package ode

import (
	"math"
	"testing"
)

func TestIntegrateDOPRI5FSALDense(t *testing.T) {
	rep, err := IntegrateDOPRI5FSALDense(
		func(_ float64, y []float64) []float64 {
			return []float64{y[1], -4.0 * y[0]}
		},
		0.0, 2.0*math.Pi, []float64{1.0, 0.0},
		RK45Options{AbsTol: 1e-10, RelTol: 1e-9},
		17,
	)
	if err != nil {
		t.Fatalf("IntegrateDOPRI5FSALDense failed: %v", err)
	}
	if !rep.FSALPropertyVerified || !rep.LocalTruncationBoundVerified || !rep.DenseHermiteC1ContinuityVerified || len(rep.DensePoints) != 17 {
		t.Fatalf("unexpected ODEDOPRI5DenseReport: %+v", rep)
	}
	if math.Abs(rep.FinalState[0]-1.0) > 1e-7 || math.Abs(rep.FinalState[1]) > 1e-7 {
		t.Fatalf("harmonic full-period final state inaccurate: %v", rep.FinalState)
	}
}
