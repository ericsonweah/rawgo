package bicgstab

import "testing"

func TestILU0BiCGSTABAdvectionDiffusionAndSpeedup(t *testing.T) {
	req := Build2DAdvectionDiffusionBiCGSTABBenchmark()
	res, err := Solve(req)
	if err != nil {
		t.Fatalf("ILU(0)-BiCGSTAB failed: %v", err)
	}
	if !res.ZeroFillSparsityVerified || !res.LocalMROrConjugacyVerified ||
		!res.PreconditionerAccelerationVerified || !res.LinearSystemConvergedVerified {
		t.Fatalf("expected all 4 BiCGSTAB certificates verified, got %+v", res)
	}
	if res.Iterations >= res.UnpreconditionedIterations {
		t.Fatalf("expected ILU(0) to strictly reduce BiCGSTAB iterations, got ilu0=%d none=%d",
			res.Iterations, res.UnpreconditionedIterations)
	}
}

func TestIC0PCG2DPoissonConjugacyAndSSOR(t *testing.T) {
	req := Build2DPoissonSPDPCGBenchmark()
	res, err := Solve(req)
	if err != nil {
		t.Fatalf("IC(0)-PCG failed: %v", err)
	}
	if !res.ZeroFillSparsityVerified || !res.LocalMROrConjugacyVerified ||
		!res.PreconditionerAccelerationVerified || !res.LinearSystemConvergedVerified {
		t.Fatalf("expected all 4 IC(0)-PCG certificates verified, got %+v", res)
	}
	if res.Iterations >= res.UnpreconditionedIterations {
		t.Fatalf("expected IC(0) to strictly accelerate PCG, got ic0=%d none=%d",
			res.Iterations, res.UnpreconditionedIterations)
	}

	// Also verify SSOR preconditioned BiCGSTAB
	ssorReq := Build2DAdvectionDiffusionBiCGSTABBenchmark()
	ssorReq.Preconditioner = "ssor"
	ssorRes, err := Solve(ssorReq)
	if err != nil || !ssorRes.LinearSystemConvergedVerified {
		t.Fatalf("SSOR-BiCGSTAB failed: err=%v res=%+v", err, ssorRes)
	}
}
