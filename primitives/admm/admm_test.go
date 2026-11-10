package admm

import (
	"math"
	"testing"
)

func TestSolveADMMLassoAndTotalVariation(t *testing.T) {
	// 1. Sparse Lasso recovery: ground truth x_true = [2.5, 0, -1.8, 0, 0]
	A := [][]float64{
		{1.0, 0.2, 0.0, 0.1, -0.1},
		{0.1, 1.0, 0.2, 0.0, 0.1},
		{0.0, 0.1, 1.0, 0.2, 0.0},
		{0.2, 0.0, 0.1, 1.0, 0.2},
		{-0.1, 0.2, 0.0, 0.1, 1.0},
		{0.8, -0.3, 0.5, 0.1, -0.2},
	}
	xTrue := []float64{2.5, 0.0, -1.8, 0.0, 0.0}
	b := make([]float64, len(A))
	for i := range A {
		for j := range xTrue {
			b[i] += A[i][j] * xTrue[j]
		}
	}

	resLasso, err := SolveADMM(ADMMRequest{
		Mode:          "lasso",
		A:             A,
		B:             b,
		Lambda:        0.15,
		Rho:           1.0,
		MaxIterations: 500,
		AbsTol:        1e-7,
		RelTol:        1e-5,
	})
	if err != nil {
		t.Fatalf("SolveADMM (lasso) failed: %v", err)
	}
	if !resLasso.PrimalDualResidualConverged || !resLasso.SubdifferentialKKTVerified || !resLasso.ObjectiveDescentVerified || !resLasso.SparsityOrTVRegularizationVerified {
		t.Fatalf("expected all ADMM Lasso invariants verified, got %+v", resLasso)
	}
	if resLasso.NonZeroSupportCount != 2 || math.Abs(resLasso.X[1]) > 1e-5 || math.Abs(resLasso.X[3]) > 1e-5 || math.Abs(resLasso.X[4]) > 1e-5 {
		t.Fatalf("expected exact support recovery {0, 2}, got X=%v (nnz=%d)", resLasso.X, resLasso.NonZeroSupportCount)
	}

	// 2. 1D Total-Variation (Rudin-Osher-Fatemi) step-function denoising
	noisySignal := []float64{1.05, 0.94, 1.03, 0.97, 3.08, 2.92, 3.04, 2.96}
	resTV, err := SolveADMM(ADMMRequest{
		Mode:          "tv",
		B:             noisySignal,
		Lambda:        0.25,
		Rho:           1.0,
		MaxIterations: 500,
		AbsTol:        1e-7,
		RelTol:        1e-5,
	})
	if err != nil {
		t.Fatalf("SolveADMM (tv) failed: %v", err)
	}
	if !resTV.PrimalDualResidualConverged || !resTV.SubdifferentialKKTVerified || !resTV.SparsityOrTVRegularizationVerified {
		t.Fatalf("expected all ADMM TV invariants verified, got %+v", resTV)
	}
	if resTV.FinalTotalVariation >= resTV.InitialTotalVariation {
		t.Fatalf("expected TV reduction: final=%v >= initial=%v", resTV.FinalTotalVariation, resTV.InitialTotalVariation)
	}
}
