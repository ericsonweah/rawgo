package ode

import (
	"math"
	"testing"
)

func TestIntegrateRKC2PeriodicHeat64Nodes(t *testing.T) {
	const n = 64
	const nu = 0.8
	dx := 2.0 * math.Pi / float64(n)
	cDiff := nu / (dx * dx)
	y0 := make([]float64, n)
	for j := 0; j < n; j++ {
		y0[j] = 1.0 + math.Sin(float64(j)*dx)
	}
	rhs := func(_ float64, u []float64) []float64 {
		out := make([]float64, n)
		for j := 0; j < n; j++ {
			out[j] = cDiff * (u[(j+1)%n] - 2.0*u[j] + u[(j-1+n)%n])
		}
		return out
	}

	traj, err := IntegrateRKC2(rhs, 0.0, 0.5, y0, RKCOptions{
		InitialStep: 0.05,
		RelTol:      1e-5,
		AbsTol:      1e-7,
	})
	if err != nil {
		t.Fatalf("IntegrateRKC2 failed: %v", err)
	}
	lam := 4.0 * cDiff * math.Sin(0.5*dx) * math.Sin(0.5*dx)
	last := traj.Points[len(traj.Points)-1]
	maxErr := 0.0
	for j := 0; j < n; j++ {
		ex := 1.0 + math.Exp(-lam*0.5)*math.Sin(float64(j)*dx)
		if d := math.Abs(last.Y[j] - ex); d > maxErr {
			maxErr = d
		}
	}
	if !traj.ZeroMatrixFactorizationsVerified || !traj.ChebyshevOrderAndDampingVerified ||
		traj.MeanStepToEulerCFLRatio < 3.0 || maxErr > 2e-4 {
		t.Fatalf("unexpected RKC2 companion trajectory: maxErr=%.3e traj=%+v", maxErr, traj)
	}
}
