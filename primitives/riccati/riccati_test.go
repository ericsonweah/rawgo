package riccati

import "testing"

func TestSolveContinuousCAREAndDiscreteDARE(t *testing.T) {
	careRes, err := Solve(BuildInvertedPendulumCAREBenchmark())
	if err != nil {
		t.Fatalf("CARE Solve failed: %v", err)
	}
	if !careRes.SymmetricPSDVerified || !careRes.RiccatiResidualVerified ||
		!careRes.ClosedLoopStabilityVerified || !careRes.BellmanCostIdentityVerified {
		t.Fatalf("expected all CARE LQR certificates verified: %+v", careRes)
	}

	dareRes, err := Solve(BuildUnstableAircraftDAREBenchmark())
	if err != nil {
		t.Fatalf("DARE Solve failed: %v", err)
	}
	if !dareRes.SymmetricPSDVerified || !dareRes.RiccatiResidualVerified ||
		!dareRes.ClosedLoopStabilityVerified || !dareRes.BellmanCostIdentityVerified {
		t.Fatalf("expected all DARE Symplectic Doubling certificates verified: %+v", dareRes)
	}
	if dareRes.StabilityMargin >= 1.0 {
		t.Fatalf("expected closed-loop Schur spectral radius < 1, got %g", dareRes.StabilityMargin)
	}
}

func TestRiccatiValidationErrors(t *testing.T) {
	if _, err := Solve(SolveRequest{Mode: "continuous"}); err == nil {
		t.Fatalf("expected error on empty matrices")
	}
	badR := BuildInvertedPendulumCAREBenchmark()
	badR.R = [][]float64{{-1.0}}
	if _, err := Solve(badR); err == nil {
		t.Fatalf("expected error on non-PD R matrix")
	}
}
