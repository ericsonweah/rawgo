package lobpcg

import (
	"errors"
	"testing"
)

func Test1DFEMGeneralizedEigenvalueAndPreconditioner(t *testing.T) {
	req := Build1DFEMVibrationGeneralizedEigenBenchmark()
	res, err := Solve(req)
	if err != nil {
		t.Fatalf("Solve(fem_rod_1d) failed: %v", err)
	}
	if !res.MonotoneRitzTraceVerified || !res.BOrthogonalityVerified ||
		!res.ResidualConvergenceVerified || !res.PreconditionedFasterVerified ||
		!res.DenseGeneralizedOracleVerified {
		t.Fatalf("unexpected FEM LOBPCG certificates: %+v", res)
	}
	if res.Iterations >= res.UnpreconditionedIterations {
		t.Fatalf("expected Jacobi preconditioner strictly fewer iterations (%d vs %d)",
			res.Iterations, res.UnpreconditionedIterations)
	}
}

func Test2DSchrodingerHarmonicOscillator(t *testing.T) {
	req := Build2DSchrodingerHarmonicOscillatorBenchmark()
	res, err := Solve(req)
	if err != nil {
		t.Fatalf("Solve(schrodinger_2d) failed: %v", err)
	}
	if !res.MonotoneRitzTraceVerified || !res.BOrthogonalityVerified ||
		!res.ResidualConvergenceVerified || !res.DenseGeneralizedOracleVerified {
		t.Fatalf("unexpected 2D Schrodinger LOBPCG certificates: %+v", res)
	}
}

func TestLOBPCGValidationErrors(t *testing.T) {
	if _, err := SolveMatrixFree(MatrixFreeProblem{Dimension: 0}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig, got %v", err)
	}
}
