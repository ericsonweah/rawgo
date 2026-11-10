package sim

import (
	"math"
	"testing"
)

func TestSimulatePointVortexDynamics2DCompanion(t *testing.T) {
	rep, err := SimulatePointVortexDynamics2D(
		[]SimPointVortex{
			{X: -0.5, Y: 0.0, Gamma: math.Pi},
			{X: 0.5, Y: 0.0, Gamma: math.Pi},
			{X: 0.0, Y: 0.8, Gamma: -0.5 * math.Pi},
			{X: 0.2, Y: -0.6, Gamma: 0.75 * math.Pi},
		},
		0.05,
		0.005,
		80,
	)
	if err != nil {
		t.Fatalf("SimulatePointVortexDynamics2D failed: %v", err)
	}
	if !rep.KelvinCirculationVerified || !rep.LinearImpulseConserved || !rep.AngularImpulseConserved || !rep.HamiltonianEnergyConserved {
		t.Fatalf("unexpected companion report: %+v", rep)
	}
}
