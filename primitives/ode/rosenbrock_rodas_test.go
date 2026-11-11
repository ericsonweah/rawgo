package ode

import (
	"math"
	"testing"
)

func TestIntegrateRosenbrockRODAS4RobertsonIndex1DAE(t *testing.T) {
	traj, err := IntegrateRosenbrockRODAS4(func(_ float64, y []float64) []float64 {
		r1 := 0.04 * y[0]
		r2 := 1e4 * y[1] * y[2]
		r3 := 3e7 * y[1] * y[1]
		return []float64{-r1 + r2, r1 - r2 - r3, y[0] + y[1] + y[2] - 1.0}
	}, 0.0, 100.0, []float64{1.0, 0.0, 0.0}, RosenbrockOptions{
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
		t.Fatalf("IntegrateRosenbrockRODAS4 failed: %v", err)
	}
	lastY := traj.Points[len(traj.Points)-1].Y
	if !traj.MassMatrixSingular || !traj.SingleLUPerStepVerified || math.Abs((lastY[0]+lastY[1]+lastY[2])-1.0) > 1e-11 {
		t.Fatalf("unexpected Rosenbrock DAE trajectory: lastY=%v traj=%+v", lastY, traj)
	}
}
