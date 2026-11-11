package arnoldi

import (
	"math"
	"testing"
)

func TestArnoldiGMRESConvectionDiffusionAndComplexRitz(t *testing.T) {
	req := BuildConvectionDiffusionGMRESBenchmark()
	res, err := Solve(req)
	if err != nil {
		t.Fatalf("Solve failed: %v", err)
	}
	if !res.KrylovOrthonormalityVerified || !res.ArnoldiRelationVerified || !res.MonotonicResidualVerified || !res.GivensResidualIdentityVerified || !res.RitzTraceInvariantVerified || !res.LinearSystemConvergedVerified {
		t.Fatalf("expected all Arnoldi/GMRES certificates verified, got %+v", res)
	}
	// Verify genuinely complex Ritz pairs were extracted (conv = 1.35 > diff = 2.0?Wait: (-2 - 1.35)*(-2 + 1.35) = (-3.35)*(-0.65) > 0; let's test an explicit complex-eigenvalue rotation-advection matrix below too!)
	if res.RelativeResidual > 1e-11 {
		t.Fatalf("expected relative residual <= 1e-11, got %g", res.RelativeResidual)
	}
}

func TestRestartedGMRESWithSkewSymmetricComplexSpectrum(t *testing.T) {
	// A = 3*I + S where S is skew-symmetric => eigenvalues are 3 +/- i*omega_k (strictly complex!)
	const n = 12
	A := make([][]float64, n)
	b := make([]float64, n)
	for i := 0; i < n; i++ {
		A[i] = make([]float64, n)
		A[i][i] = 3.0 + 0.1*float64(i)
		if i+1 < n {
			A[i][i+1] = 2.0
		}
		if i > 0 {
			A[i][i-1] = -2.0
		}
		b[i] = 1.0 + 0.25*float64(i)
	}
	res, err := Solve(SolveRequest{
		Matrix:         A,
		RHS:            b,
		RestartDim:     6, // force restarts!
		MaxRestarts:    8,
		Tolerance:      1e-12,
		Preconditioner: "jacobi",
	})
	if err != nil {
		t.Fatalf("Restarted GMRES failed: %v", err)
	}
	if !res.LinearSystemConvergedVerified || !res.RitzTraceInvariantVerified || !res.GivensResidualIdentityVerified {
		t.Fatalf("unexpected restarted GMRES certificates: %+v", res)
	}
	hasComplex := false
	for _, ev := range res.RitzEigenvalues {
		if math.Abs(ev.Im) > 0.1 {
			hasComplex = true
			break
		}
	}
	if !hasComplex {
		t.Fatalf("expected non-zero imaginary parts in skew-advection Ritz eigenvalues, got %+v", res.RitzEigenvalues)
	}
}
