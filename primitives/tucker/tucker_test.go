package tucker

import (
	"math"
	"testing"
)

func TestTuckerHOSVDCPALSAndSoftImputeCompletion(t *testing.T) {
	// Construct an exact multilinear rank-(1,1,1) 3x3x3 tensor T[i][j][k] = a[i]*b[j]*c[k]
	a := []float64{1.0, 2.0, 3.0}
	b := []float64{0.5, 1.5, 2.5}
	c := []float64{2.0, -1.0, 4.0}

	T := make([][][]float64, 3)
	for i := 0; i < 3; i++ {
		T[i] = make([][]float64, 3)
		for j := 0; j < 3; j++ {
			T[i][j] = make([]float64, 3)
			for k := 0; k < 3; k++ {
				T[i][j][k] = a[i] * b[j] * c[k]
			}
		}
	}

	hosvd, err := DecomposeTuckerHOSVD(T, 1, 1, 1)
	if err != nil {
		t.Fatalf("DecomposeTuckerHOSVD failed: %v", err)
	}
	if hosvd.RelativeError > 1e-9 {
		t.Fatalf("expected exact rank-(1,1,1) HOSVD reconstruction, got relErr=%e", hosvd.RelativeError)
	}

	cp, err := DecomposeCPALS(T, 1, 30)
	if err != nil {
		t.Fatalf("DecomposeCPALS failed: %v", err)
	}
	if cp.RelativeError > 1e-7 {
		t.Fatalf("expected rank-1 CP-ALS reconstruction, got relErr=%e", cp.RelativeError)
	}

	// Rank-1 3x3 matrix M[i][j] = (i+1)*(j+1) with entry (2,2) masked out
	M := [][]float64{
		{1, 2, 3},
		{2, 4, 6},
		{3, 6, 0}, // true value at (2,2) is 9
	}
	obs := [][]bool{
		{true, true, true},
		{true, true, true},
		{true, true, false},
	}
	comp, err := CompleteMatrixSoftImpute(M, obs, 0.05, 60)
	if err != nil {
		t.Fatalf("CompleteMatrixSoftImpute failed: %v", err)
	}
	if math.Abs(comp.CompletedMatrix[2][2]-9.0) > 0.5 {
		t.Fatalf("expected completed entry (2,2) near 9.0, got %.4f", comp.CompletedMatrix[2][2])
	}
}
