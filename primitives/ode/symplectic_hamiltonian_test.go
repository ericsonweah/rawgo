package ode

import (
	"math"
	"testing"
)

func TestIntegrateHamiltonianYoshida6AndSymplecticity(t *testing.T) {
	kepler := SeparableHamiltonian{
		Masses: []float64{1.0, 1.0},
		GradV: func(q []float64) []float64 {
			r2 := q[0]*q[0] + q[1]*q[1]
			r3 := r2 * math.Sqrt(r2)
			return []float64{q[0] / r3, q[1] / r3}
		},
		Energy: func(q, p []float64) float64 {
			return 0.5*(p[0]*p[0]+p[1]*p[1]) - 1.0/math.Hypot(q[0], q[1])
		},
	}
	q0 := []float64{0.5, 0.0}
	p0 := []float64{0.0, math.Sqrt(3.0)}
	rep, err := IntegrateHamiltonianYoshida(kepler, "yoshida6", q0, p0, 2.0*math.Pi/400.0, 400)
	if err != nil {
		t.Fatalf("IntegrateHamiltonianYoshida failed: %v", err)
	}
	if !rep.SymplecticityVerified || !rep.LiouvilleVolumeVerified || !rep.TimeReversibilityVerified || rep.MaxEnergyDrift > 1e-8 {
		t.Fatalf("unexpected Yoshida-6 geometric report: %+v", rep)
	}
}
