package solver

import (
	"math"
	"testing"
)

func TestSolveNonSymmetricGMRESConvectionDiffusion(t *testing.T) {
	const n = 16
	A := make([][]float64, n)
	b := make([]float64, n)
	for i := 0; i < n; i++ {
		A[i] = make([]float64, n)
		A[i][i] = 2.0
		if i > 0 {
			A[i][i-1] = -3.25
		}
		if i+1 < n {
			A[i][i+1] = 1.25
		}
		b[i] = math.Sin(float64(i+1) * math.Pi / float64(n+1))
	}
	rep, err := SolveNonSymmetricGMRES(A, b, 12, 16, 1e-12)
	if err != nil {
		t.Fatalf("SolveNonSymmetricGMRES failed: %v", err)
	}
	if !rep.Converged || !rep.KrylovOrthonormalityVerified || !rep.GivensResidualIdentityVerified {
		t.Fatalf("unexpected GMRESReport: %+v", rep)
	}
}
