package lattice

import (
	"math"
	"testing"
)

func TestGramSchmidtAndLLLReduction(t *testing.T) {
	// Classic badly-skewed 3D lattice basis with small determinant
	basis := [][]int64{
		{1, 1, 1},
		{-1, 0, 2},
		{3, 5, 6},
	}

	res, err := LLLReduce(basis, 0.75)
	if err != nil {
		t.Fatalf("LLLReduce failed: %v", err)
	}
	if !res.SizeReduced || !res.LovaszSatisfied {
		t.Fatalf("expected size-reduced and Lovasz-satisfied basis, got size=%v lovasz=%v", res.SizeReduced, res.LovaszSatisfied)
	}
	if res.ReducedDefect >= res.InitialDefect {
		t.Fatalf("expected orthogonality defect to decrease: initial=%.4f reduced=%.4f", res.InitialDefect, res.ReducedDefect)
	}
	// Shortest vector in this classic lattice has norm sqrt(2) (e.g. [0, 1, 0] or [1, 0, 1])
	if res.ShortestNorm > 2.0 {
		t.Fatalf("expected shortest vector norm <= 2.0, got %.4f (%v)", res.ShortestNorm, res.ShortestVector)
	}

	// Verify U * basis == ReducedBasis
	n := len(basis)
	m := len(basis[0])
	for i := 0; i < n; i++ {
		for j := 0; j < m; j++ {
			var sum int64
			for k := 0; k < n; k++ {
				sum += res.UnimodularTransform[i][k] * basis[k][j]
			}
			if sum != res.ReducedBasis[i][j] {
				t.Fatalf("U * B mismatch at (%d,%d): got %d want %d", i, j, sum, res.ReducedBasis[i][j])
			}
		}
	}
}

func TestBabaiNearestPlaneCVP(t *testing.T) {
	basis := [][]int64{
		{10, 1, 0},
		{13, 4, 2},
		{19, 7, 5},
	}
	// Construct a known lattice point v = 2*b0 - 1*b1 + 3*b2 = [64, 19, 13] and add small noise
	target := []float64{64.15, 18.90, 13.10}

	cvp, err := BabaiNearestPlane(basis, target, 0.75)
	if err != nil {
		t.Fatalf("BabaiNearestPlane failed: %v", err)
	}
	if !cvp.ApproximationOK {
		t.Fatalf("expected Babai residual bound to hold, got dist=%.4f", cvp.Distance)
	}
	want := []int64{64, 19, 13}
	for i := range want {
		if cvp.LatticeVector[i] != want[i] {
			t.Fatalf("expected exact lattice vector %v, got %v", want, cvp.LatticeVector)
		}
	}
	expectedDist := math.Sqrt(0.15*0.15 + 0.10*0.10 + 0.10*0.10)
	if math.Abs(cvp.Distance-expectedDist) > 1e-6 {
		t.Fatalf("expected distance %.6f, got %.6f", expectedDist, cvp.Distance)
	}
}

func TestFindSISShortVector(t *testing.T) {
	A := [][]int64{
		{17, 29, 43, 61},
		{11, 37, 53, 71},
	}
	q := int64(97)

	sis, err := FindSISShortVector(A, q, 0.75)
	if err != nil {
		t.Fatalf("FindSISShortVector failed: %v", err)
	}
	if !sis.SyndromeZeroMod {
		t.Fatalf("expected A * z == 0 (mod %d), got %v", q, sis.ShortVector)
	}
	if sis.EuclideanNorm <= 0 || sis.EuclideanNorm > 20.0 {
		t.Fatalf("expected short non-zero vector norm in (0, 20], got %.4f (%v)", sis.EuclideanNorm, sis.ShortVector)
	}
}
