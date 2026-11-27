package ode

import (
	"math"
	"testing"
)

func TestIntegrateGearBDFRobertsonStiffKinetics(t *testing.T) {
	robertson := func(_ float64, y []float64) []float64 {
		r1 := 0.04 * y[0]
		r2 := 1e4 * y[1] * y[2]
		r3 := 3e7 * y[1] * y[1]
		return []float64{-r1 + r2, r1 - r2 - r3, r3}
	}
	traj, err := IntegrateGearBDF(robertson, 0.0, 100.0, []float64{1.0, 0.0, 0.0}, GearBDFOptions{
		InitialStep: 1e-6,
		RelTol:      1e-7,
		AbsTol:      1e-10,
		MaxOrder:    5,
	})
	if err != nil {
		t.Fatalf("IntegrateGearBDF Robertson failed: %v", err)
	}
	last := traj.Points[len(traj.Points)-1].Y
	massErr := math.Abs((last[0] + last[1] + last[2]) - 1.0)
	if massErr > 1e-10 || traj.MaxOrderUsed < 3 || traj.StepDynamicRange < 1e4 {
		t.Fatalf("unexpected Robertson Gear BDF result: massErr=%g maxOrder=%d dynRange=%g",
			massErr, traj.MaxOrderUsed, traj.StepDynamicRange)
	}
}
