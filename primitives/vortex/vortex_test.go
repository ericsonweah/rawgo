package vortex

import (
	"math"
	"testing"
)

func TestSimulatePointVortices2DBiotSavartAndNoetherInvariants(t *testing.T) {
	// 1. Co-rotating vortex pair (+Gamma, +Gamma) at (-0.5, 0) and (+0.5, 0) rotating around origin,
	// plus a third asymmetric vortex to test general N-vortex Hamiltonian & Impulse conservation.
	req := SimulationRequest{
		CoreRadius: 0.05,
		TimeStep:   0.005,
		Steps:      80,
		Vortices: []PointVortex{
			{X: -0.5, Y: 0.0, Gamma: math.Pi},
			{X: 0.5, Y: 0.0, Gamma: math.Pi},
			{X: 0.0, Y: 0.8, Gamma: -0.5 * math.Pi},
			{X: 0.2, Y: -0.6, Gamma: 0.75 * math.Pi},
		},
	}

	res, err := SimulatePointVortices2D(req)
	if err != nil {
		t.Fatalf("SimulatePointVortices2D failed: %v", err)
	}
	if !res.KelvinCirculationVerified || !res.LinearImpulseConserved || !res.AngularImpulseConserved || !res.HamiltonianEnergyConserved {
		t.Fatalf("expected all 4 Noether invariants (Kelvin circulation, linear impulse, angular impulse, Kirchhoff-Routh Hamiltonian) conserved, got %+v", res)
	}
}
