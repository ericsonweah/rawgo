package fvm

import (
	"math"
	"testing"
)

func TestSimulateHyperbolicWENO5SSPRK3VsMUSCL(t *testing.T) {
	const n = 64
	const steps = 160
	const dt = 0.00125 // T = 0.2
	u0 := make([]float64, n)
	exact := make([]float64, n)
	dx := 1.0 / float64(n)
	for i := 0; i < n; i++ {
		x := (float64(i) + 0.5) * dx
		u0[i] = math.Sin(2.0 * math.Pi * x)
		exact[i] = math.Sin(2.0 * math.Pi * (x - 0.2))
	}

	wRes, err := SimulateHyperbolicWENO5SSPRK3("advection", "weno5_z", "periodic", 1.0, 1.0, u0, steps, dt)
	if err != nil {
		t.Fatalf("SimulateHyperbolicWENO5SSPRK3 failed: %v", err)
	}
	if !wRes.PartitionOfUnityVerified || !wRes.DiscreteMassConservationVerified {
		t.Fatalf("expected WENO5 conservation & unity verified, got %+v", wRes)
	}

	mRes, err := SimulateHyperbolicConservationFVM(SimulationRequest{
		Equation:     "advection",
		AdvectionVel: 1.0,
		FluxScheme:   "godunov",
		Limiter:      "minmod",
		Boundary:     "periodic",
		DomainLength: 1.0,
		InitialCells: u0,
		Steps:        steps,
		DT:           dt,
	})
	if err != nil {
		t.Fatalf("SimulateHyperbolicConservationFVM failed: %v", err)
	}

	var errWENO, errMUSCL float64
	for i := 0; i < n; i++ {
		errWENO += math.Abs(wRes.FinalCells[i]-exact[i]) * dx
		errMUSCL += math.Abs(mRes.FinalCells[i]-exact[i]) * dx
	}
	if errWENO > 1e-6 || errWENO*100 >= errMUSCL {
		t.Fatalf("expected 5th-order WENO5 L1 error (%g) << 2nd-order MUSCL L1 error (%g)", errWENO, errMUSCL)
	}
}
