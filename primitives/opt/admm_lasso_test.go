package opt

import "testing"

func TestSolveLassoADMMCompanion(t *testing.T) {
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
	rep, err := SolveLassoADMM(A, b, 0.15, 500)
	if err != nil {
		t.Fatalf("SolveLassoADMM failed: %v", err)
	}
	if !rep.PrimalDualResidualConverged || !rep.SubdifferentialKKTVerified || rep.NonZeroSupportCount != 2 {
		t.Fatalf("unexpected companion report: %+v", rep)
	}
}
