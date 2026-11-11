package ode

import (
	"math"
	"testing"
)

func TestIntegrateETDRK4DiagonalStiffSemilinear(t *testing.T) {
	// Stiff multi-scale system with exact analytical solution y_i(t) = exp(-t) / (1 + i):
	// dy_i/dt = lambda_i * y_i + (-y_i^3 + s_i(t))
	// where lambda_i spans [0, -1e-9, -10, -2500] (stiffness ratio > 10^12, including zero mode!).
	lambdas := []float64{0.0, -1e-9, -10.0, -2500.0}
	n := len(lambdas)
	exact := func(tm float64) []float64 {
		out := make([]float64, n)
		et := math.Exp(-tm)
		for i := 0; i < n; i++ {
			out[i] = et / float64(i+1)
		}
		return out
	}
	nonlin := func(tm float64, y []float64) []float64 {
		ex := exact(tm)
		out := make([]float64, n)
		for i := 0; i < n; i++ {
			// y_i'(t) = -ex[i] = lambda_i*ex[i] - ex[i]^3 + s_i(t) => s_i(t) = (-1 - lambda_i)*ex[i] + ex[i]^3
			si := (-1.0-lambdas[i])*ex[i] + ex[i]*ex[i]*ex[i]
			out[i] = -y[i]*y[i]*y[i] + si
		}
		return out
	}

	y0 := exact(0.0)
	traj20, err := IntegrateETDRK4Diagonal(lambdas, nonlin, 0.0, 1.0, y0, ETDRK4Options{Steps: 20})
	if err != nil {
		t.Fatalf("IntegrateETDRK4Diagonal(20) failed: %v", err)
	}
	traj40, err := IntegrateETDRK4Diagonal(lambdas, nonlin, 0.0, 1.0, y0, ETDRK4Options{Steps: 40})
	if err != nil {
		t.Fatalf("IntegrateETDRK4Diagonal(40) failed: %v", err)
	}

	if !traj20.CancellationFreeContourOK || !traj20.ZeroMatrixFactorizationsOK {
		t.Fatalf("expected ETDRK4 certificates true, got %+v", traj20)
	}
	// h = 0.05 vs RK4 stability limit 2.785/2500 = 0.001114 => ~44.9x explicit RK4 CFL!
	if traj20.StepToExplicitRK4CFLRatio < 40.0 {
		t.Fatalf("expected super-CFL ratio > 40x, got %.2fx", traj20.StepToExplicitRK4CFLRatio)
	}

	exEnd := exact(1.0)
	err20, err40 := 0.0, 0.0
	yEnd20 := traj20.Points[len(traj20.Points)-1].Y
	yEnd40 := traj40.Points[len(traj40.Points)-1].Y
	for i := 0; i < n; i++ {
		if d := math.Abs(yEnd20[i] - exEnd[i]); d > err20 {
			err20 = d
		}
		if d := math.Abs(yEnd40[i] - exEnd[i]); d > err40 {
			err40 = d
		}
	}
	if err40 > 1e-8 {
		t.Fatalf("expected high accuracy err40 < 1e-8, got %e", err40)
	}
	order := math.Log2(err20 / err40)
	if order < 3.6 {
		t.Fatalf("expected stiff convergence order >= 3.6, got %.3f (err20=%e, err40=%e)", order, err20, err40)
	}
}
