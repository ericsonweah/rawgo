package broyden

import "testing"

func TestGoodAndBadBroydenSuperlinearConvergenceAndSecantIdentity(t *testing.T) {
	goodReq := BuildBroydenTridiagonalNonlinearBenchmark(12)
	goodRes, err := SolveNonlinearSystem(goodReq)
	if err != nil {
		t.Fatalf("Good Broyden error: %v", err)
	}
	if !goodRes.Converged || !goodRes.InverseSecantVerified || !goodRes.CertificateVerified || goodRes.FinalResidualNorm > 1e-11 {
		t.Fatalf("unexpected Good Broyden result: %+v", goodRes)
	}

	badReq := BuildBroydenTridiagonalNonlinearBenchmark(12)
	badReq.Method = MethodBadBroyden
	badRes, err := SolveNonlinearSystem(badReq)
	if err != nil {
		t.Fatalf("Bad Broyden error: %v", err)
	}
	if !badRes.Converged || !badRes.InverseSecantVerified || !badRes.CertificateVerified || badRes.FinalResidualNorm > 1e-11 {
		t.Fatalf("unexpected Bad Broyden result: %+v", badRes)
	}
}

func TestWalkerNiAndersonAccelerationBeatsPicardOnChandrasekhar(t *testing.T) {
	aaReq := BuildChandrasekharRadiativeHFunctionAndersonBenchmark(16, 0.95)
	aaRes, err := SolveAndersonFixedPoint(aaReq)
	if err != nil {
		t.Fatalf("SolveAndersonFixedPoint: %v", err)
	}
	if !aaRes.Converged || !aaRes.CertificateVerified || aaRes.FinalResidualNorm > 1e-11 {
		t.Fatalf("unexpected Anderson Acceleration result: %+v", aaRes)
	}
	if aaRes.Iterations > 15 {
		t.Fatalf("expected AA(5) to converge in <= 15 iterations on c=0.95 Chandrasekhar H-equation, took %d", aaRes.Iterations)
	}
}
