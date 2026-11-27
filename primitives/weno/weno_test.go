package weno

import "testing"

func TestWENO5FifthOrderConvergenceAndShockConservation(t *testing.T) {
	for _, scheme := range []string{"weno5_z", "weno5_js"} {
		rep, err := RunWENO5ConvergenceAndShockBenchmark(scheme)
		if err != nil {
			t.Fatalf("RunWENO5ConvergenceAndShockBenchmark(%s) failed: %v", scheme, err)
		}
		if !rep.FifthOrderAccuracyVerified || !rep.DiscreteMassConservationVerified || !rep.NonOscillatoryShockVerified {
			t.Fatalf("expected 5th-order accuracy, exact mass conservation, and shock stability for %s, got %+v", scheme, rep)
		}
	}
}

func TestBuckleyLeverettNonConvexShock(t *testing.T) {
	u0 := make([]float64, 64)
	for i := range u0 {
		if i < 24 {
			u0[i] = 0.95
		} else {
			u0[i] = 0.05
		}
	}
	res, err := Simulate(SimulateRequest{
		Equation:      "buckley_leverett",
		Scheme:        "weno5_z",
		FluxSplitting: "local_lf",
		Boundary:      "outflow",
		MobilityRatio: 0.5,
		DomainLength:  1.0,
		InitialState:  u0,
		Steps:         50,
		DT:            0.002,
	})
	if err != nil {
		t.Fatalf("Buckley-Leverett WENO5 simulation failed: %v", err)
	}
	if !res.PartitionOfUnityVerified || !res.NonOscillatoryShockVerified {
		t.Fatalf("unexpected Buckley-Leverett certificates: %+v", res)
	}
}
