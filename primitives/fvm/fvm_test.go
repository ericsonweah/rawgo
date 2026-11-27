package fvm

import (
	"math"
	"testing"
)

func TestSimulateHyperbolicConservationFVMShockAndTVD(t *testing.T) {
	// 1. Periodic Burgers wave steepening into a shock with MUSCL Minmod TVD & Rusanov flux
	n := 64
	initCells := make([]float64, n)
	for i := 0; i < n; i++ {
		x := (float64(i) + 0.5) / float64(n)
		initCells[i] = 1.0 + 0.5*math.Sin(2.0*math.Pi*x)
	}
	res, err := SimulateHyperbolicConservationFVM(SimulationRequest{
		Equation:     "burgers",
		FluxScheme:   "rusanov",
		Limiter:      "minmod",
		Boundary:     "periodic",
		DomainLength: 1.0,
		InitialCells: initCells,
		Steps:        40,
		DT:           0.004,
	})
	if err != nil {
		t.Fatalf("SimulateHyperbolicConservationFVM failed: %v", err)
	}
	if !res.MassConserved || res.MassDefect > 1e-12 {
		t.Fatalf("expected machine-precision discrete mass conservation, got defect=%e", res.MassDefect)
	}
	if !res.TVDVerified || res.MaxTVStepIncrease > 1e-11 {
		t.Fatalf("expected Total Variation Diminishing (TVD) evolution, got MaxTVStepIncrease=%e", res.MaxTVStepIncrease)
	}
	if res.MaxInterfaceGradient <= 3.5 {
		t.Fatalf("expected Burgers wave steepening (gradient > 3.5), got %v", res.MaxInterfaceGradient)
	}

	// 2. Godunov Riemann shock step problem (uL = 2.0 > uR = 0.5, shock speed s = 1.25)
	riemannCells := make([]float64, 40)
	for i := 0; i < 40; i++ {
		if i < 15 {
			riemannCells[i] = 2.0
		} else {
			riemannCells[i] = 0.5
		}
	}
	godunovRes, err := SimulateHyperbolicConservationFVM(SimulationRequest{
		Equation:     "burgers",
		FluxScheme:   "godunov",
		Limiter:      "minmod",
		Boundary:     "neumann",
		DomainLength: 1.0,
		InitialCells: riemannCells,
		Steps:        25,
		DT:           0.005,
	})
	if err != nil {
		t.Fatalf("Godunov Riemann simulation failed: %v", err)
	}
	if !godunovRes.TVDVerified {
		t.Fatalf("expected Godunov Riemann shock propagation to be strictly TVD, got %+v", godunovRes)
	}
}
