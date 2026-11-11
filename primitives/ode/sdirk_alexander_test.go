package ode

import (
	"math"
	"testing"
)

func TestIntegrateSDIRK4RobertsonDAEAndRosenbrockAgreement(t *testing.T) {
	robertson := func(_ float64, y []float64) []float64 {
		return []float64{
			-0.04*y[0] + 1e4*y[1]*y[2],
			0.04*y[0] - 1e4*y[1]*y[2] - 3e7*y[1]*y[1],
			y[0] + y[1] + y[2] - 1.0,
		}
	}
	mass := [][]float64{{1, 0, 0}, {0, 1, 0}, {0, 0, 0}}

	sdirkTraj, err := IntegrateSDIRK4(robertson, 0, 40.0, []float64{1.0, 0.0, 0.0}, SDIRKOptions{
		MassMatrix:  mass,
		InitialStep: 1e-6,
		MaxStep:     10.0,
		RelTol:      1e-7,
		AbsTol:      1e-10,
	})
	if err != nil {
		t.Fatalf("IntegrateSDIRK4 failed: %v", err)
	}
	if !sdirkTraj.MassMatrixSingular || !sdirkTraj.SharedStageLUVerified || !sdirkTraj.NonlinearStageResidualVerified {
		t.Fatalf("SDIRK4 certificates failed: %+v", sdirkTraj)
	}

	rosTraj, err := IntegrateRosenbrockRODAS4(robertson, 0, 40.0, []float64{1.0, 0.0, 0.0}, RosenbrockOptions{
		MassMatrix:  mass,
		InitialStep: 1e-6,
		MaxStep:     10.0,
		RelTol:      1e-7,
		AbsTol:      1e-10,
	})
	if err != nil {
		t.Fatalf("IntegrateRosenbrockRODAS4 failed: %v", err)
	}

	yS := sdirkTraj.Points[len(sdirkTraj.Points)-1].Y
	yR := rosTraj.Points[len(rosTraj.Points)-1].Y
	for i := 0; i < 3; i++ {
		if math.Abs(yS[i]-yR[i]) > 1e-4 {
			t.Fatalf("SDIRK4 vs RODAS4 Robertson state[%d] mismatch: %v vs %v", i, yS[i], yR[i])
		}
	}
	if math.Abs(yS[0]+yS[1]+yS[2]-1.0) > 1e-11 {
		t.Fatalf("algebraic mass conservation defect: %e", math.Abs(yS[0]+yS[1]+yS[2]-1.0))
	}
}
