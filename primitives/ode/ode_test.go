package ode

import (
	"math"
	"testing"
)

func TestDormandPrinceRK45SymplecticVerletAndStiffBackwardEuler(t *testing.T) {
	// 1. Adaptive Dormand-Prince RK45 on harmonic oscillator: y'' = -y => y0' = y1, y1' = -y0
	// Exact solution for y(0)=[1, 0] at t = 2*pi is [1, 0].
	oscRHS := func(_ float64, y []float64) []float64 {
		return []float64{y[1], -y[0]}
	}
	traj := IntegrateDormandPrinceRK45(oscRHS, 0, 2*math.Pi, []float64{1.0, 0.0}, RK45Options{
		InitialStep: 0.1,
		AbsTol:      1e-8,
		RelTol:      1e-7,
	})
	last := traj.Points[len(traj.Points)-1].Y
	if math.Abs(last[0]-1.0) > 1e-4 || math.Abs(last[1]-0.0) > 1e-4 {
		t.Fatalf("expected RK45 harmonic oscillator at 2*pi to be [1, 0], got [%.6f, %.6f]", last[0], last[1])
	}

	// 2. Symplectic Velocity-Verlet energy conservation over 2000 steps
	ham := HarmonicOscillatorSystem(1.0, 4.0) // omega = 2, H = 0.5*p^2 + 2*q^2
	symp := IntegrateSymplecticVerlet(ham, []float64{1.0}, []float64{0.0}, 0.01, 2000)
	if symp.MaxEnergyDrift > 1e-3 {
		t.Fatalf("expected bounded symplectic energy drift < 1e-3, got %.6f (E0=%.6f, Ef=%.6f)",
			symp.MaxEnergyDrift, symp.InitialEnergy, symp.FinalEnergy)
	}

	// 3. Stiff ODE system: y0' = -1000*y0 + 1000*y1, y1' = -y1 with y(0) = [2, 1].
	// Explicit Euler with h=0.05 would explode (|1 - 1000*0.05| = 49 >> 1), whereas Backward Euler remains stable.
	stiffRHS := func(_ float64, y []float64) []float64 {
		return []float64{
			-1000.0*y[0] + 1000.0*y[1],
			-1.0 * y[1],
		}
	}
	stiffTraj, err := IntegrateBackwardEuler(stiffRHS, 0, 1.0, 0.05, []float64{2.0, 1.0})
	if err != nil {
		t.Fatalf("IntegrateBackwardEuler failed: %v", err)
	}
	yEnd := stiffTraj.Points[len(stiffTraj.Points)-1].Y
	// At t=1.0, fast mode has decayed to y0 ≈ y1 ≈ e^{-1} ≈ 0.36788
	if math.Abs(yEnd[0]-yEnd[1]) > 1e-2 || math.Abs(yEnd[1]-math.Exp(-1.0)) > 0.03 {
		t.Fatalf("expected stiff modes converged near e^-1 ≈ 0.3679, got y=%v", yEnd)
	}
}
