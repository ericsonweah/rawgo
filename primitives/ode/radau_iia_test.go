package ode

import (
	"math"
	"testing"
)

func TestIntegrateRadauIIARobertsonIndex1DAE(t *testing.T) {
	dae := func(_ float64, y []float64) []float64 {
		return []float64{
			-0.04*y[0] + 1e4*y[1]*y[2],
			0.04*y[0] - 1e4*y[1]*y[2] - 3e7*y[1]*y[1],
			1.0 - (y[0] + y[1] + y[2]),
		}
	}
	traj, err := IntegrateRadauIIA(dae, 0.0, 100.0, []float64{1, 0, 0}, RadauIIAOptions{
		MassMatrix: [][]float64{
			{1, 0, 0},
			{0, 1, 0},
			{0, 0, 0},
		},
		InitialStep: 1e-6,
		RelTol:      1e-7,
		AbsTol:      1e-10,
	})
	if err != nil {
		t.Fatalf("IntegrateRadauIIA Robertson DAE failed: %v", err)
	}
	last := traj.Points[len(traj.Points)-1].Y
	algDrift := math.Abs(1.0 - (last[0] + last[1] + last[2]))
	if !traj.MassMatrixSingular || algDrift > 1e-11 || traj.StepDynamicRange < 1e4 {
		t.Fatalf("unexpected Radau IIA DAE trajectory: singular=%v drift=%g dyn=%g",
			traj.MassMatrixSingular, algDrift, traj.StepDynamicRange)
	}
}
