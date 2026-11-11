package ode

import (
	"math"
	"testing"
)

func TestIntegrateIMEXARS443StiffSplitOscillator(t *testing.T) {
	const mu = 2000.0
	fExp := func(_ float64, y []float64) []float64 {
		r2 := y[0]*y[0] + y[1]*y[1]
		return []float64{
			-y[1] + (1.0-r2)*y[0],
			y[0] + (1.0-r2)*y[1],
		}
	}
	gImp := func(tm float64, y []float64) []float64 {
		d0 := y[0] - math.Cos(tm)
		d1 := y[1] - math.Sin(tm)
		return []float64{
			-mu * d0,
			-mu * (d1 + 0.25*d0*d0),
		}
	}

	traj, err := IntegrateIMEXARS443(fExp, gImp, 0.0, 1.5, []float64{1.0, 0.0}, IMEXOptions{
		InitialStep: 0.005,
		RelTol:      1e-7,
		AbsTol:      1e-9,
	})
	if err != nil {
		t.Fatalf("IntegrateIMEXARS443 failed: %v", err)
	}
	last := traj.Points[len(traj.Points)-1]
	errInf := math.Max(math.Abs(last.Y[0]-math.Cos(1.5)), math.Abs(last.Y[1]-math.Sin(1.5)))
	if !traj.SharedStageLUVerified || !traj.NonlinearStageResidualVerified || errInf > 2e-5 {
		t.Fatalf("unexpected IMEX ARS443 companion trajectory: err=%.3e traj=%+v", errInf, traj)
	}
}
