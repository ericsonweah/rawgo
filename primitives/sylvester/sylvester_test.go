package sylvester

import (
	"errors"
	"math"
	"testing"
)

func TestComplexConjugateObserverContinuousSylvester(t *testing.T) {
	req := BuildComplexConjugateObserverSylvesterBenchmark()
	res, err := Solve(req)
	if err != nil {
		t.Fatalf("Solve continuous Sylvester failed: %v", err)
	}
	if !res.SchurOrthogonalityVerified || !res.SchurQuasiTriangularVerified ||
		!res.SylvesterResidualVerified || !res.KroneckerCrossCheckVerified || !res.PositiveSeparationVerified {
		t.Fatalf("expected all formal Sylvester certificates verified, got %+v", res)
	}
	if res.Num2x2BlocksA != 2 || res.Num2x2BlocksB != 1 {
		t.Fatalf("expected 2 complex 2x2 Schur blocks in A and 1 in B, got A=%d B=%d", res.Num2x2BlocksA, res.Num2x2BlocksB)
	}
	if res.SeparationSigmaMin <= 0.05 {
		t.Fatalf("expected positive separation sigma_min > 0.05, got %.6e", res.SeparationSigmaMin)
	}
}

func TestDiscreteSteinSylvesterAndExceptionalSchurCases(t *testing.T) {
	req := BuildDiscreteSylvesterObserverBenchmark()
	res, err := Solve(req)
	if err != nil {
		t.Fatalf("Solve discrete Sylvester failed: %v", err)
	}
	if !res.SchurOrthogonalityVerified || !res.SchurQuasiTriangularVerified ||
		!res.SylvesterResidualVerified || !res.KroneckerCrossCheckVerified || !res.PositiveSeparationVerified {
		t.Fatalf("expected all discrete Sylvester certificates verified, got %+v", res)
	}
	if res.Num2x2BlocksA != 2 || res.Num2x2BlocksB != 1 {
		t.Fatalf("expected complex 2x2 Schur blocks A=2 B=1, got A=%d B=%d", res.Num2x2BlocksA, res.Num2x2BlocksB)
	}

	// Cyclic permutation matrix (tests exceptional shift in Francis double-shift QR!)
	perm := [][]float64{
		{0, 1, 0},
		{0, 0, 1},
		{1, 0, 0},
	}
	schurPerm, err := ComputeRealSchur(perm)
	if err != nil {
		t.Fatalf("ComputeRealSchur cyclic permutation failed: %v", err)
	}
	if !schurPerm.OrthogonalityVerified || !schurPerm.QuasiTriangularValid || schurPerm.Num2x2Blocks != 1 {
		t.Fatalf("unexpected cyclic permutation Schur result: %+v", schurPerm)
	}

	// Singular Sylvester operator detection: A and -B share eigenvalue 2.0 (2.0 + (-2.0) == 0)
	_, err = Solve(SolveRequest{
		Mode: "continuous",
		A:    [][]float64{{2.0, 1.0}, {0.0, -1.0}},
		B:    [][]float64{{-2.0, 0.0}, {0.5, 3.0}},
		C:    [][]float64{{1.0, 0.0}, {0.0, 1.0}},
	})
	if !errors.Is(err, ErrSingularSylvesterOperator) {
		t.Fatalf("expected ErrSingularSylvesterOperator, got %v", err)
	}

	sepZero, err := SeparationContinuous(
		[][]float64{{2.0, 1.0}, {0.0, -1.0}},
		[][]float64{{-2.0, 0.0}, {0.5, 3.0}},
	)
	if err != nil || math.Abs(sepZero) > 1e-12 {
		t.Fatalf("expected zero separation for overlapping spectrum, got %.3e (err=%v)", sepZero, err)
	}
}
