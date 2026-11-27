package tensor

import (
	"math"
	"testing"
)

func TestDecomposeTensorRPCA(t *testing.T) {
	m, n := 10, 10
	M := make([][]float64, m)
	for i := 0; i < m; i++ {
		M[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			M[i][j] = 1.5 * math.Sin(0.4*float64(i+1)) * math.Cos(0.35*float64(j+1))
		}
	}
	M[1][2] += 5.5
	M[5][7] -= 6.0
	M[8][3] += 4.8

	rep, err := DecomposeTensorRPCA(M, 0, 600)
	if err != nil {
		t.Fatalf("DecomposeTensorRPCA failed: %v", err)
	}
	if rep.RecoveredRank != 1 || rep.SparseSupportSize != 3 || !rep.PrimalFeasibilityVerified || !rep.KKTSubdifferentialVerified || !rep.StrongDualityCertificateVerified {
		t.Fatalf("unexpected TensorRPCA report: %+v", rep)
	}
}
