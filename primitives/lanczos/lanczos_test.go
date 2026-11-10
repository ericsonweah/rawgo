package lanczos

import (
	"math"
	"testing"
)

func TestSymmetricLanczosPaigeResidualAndSturmSlicing(t *testing.T) {
	req := BuildPoisson2DLanczosBenchmark()
	res, err := Solve(req)
	if err != nil {
		t.Fatalf("Solve failed: %v", err)
	}
	if !res.KrylovOrthonormalityVerified || !res.ThreeTermRelationVerified || !res.RitzResidualIdentityVerified || !res.SturmCountConsistencyVerified {
		t.Fatalf("expected all Lanczos certificates verified, got %+v", res)
	}
	// Exact smallest eigenvalue of 4x4 2D Poisson is 4 - 4*cos(pi/5) = 0.7639320225002102
	// Exact largest eigenvalue is 4 - 4*cos(4*pi/5) = 7.23606797749979
	exactMin := 4.0 - 4.0*math.Cos(math.Pi/5.0)
	exactMax := 4.0 - 4.0*math.Cos(4.0*math.Pi/5.0)
	if math.Abs(res.RitzPairs[0].Value-exactMin) > 1e-11 {
		t.Fatalf("expected smallest Ritz value %.12f, got %.12f", exactMin, res.RitzPairs[0].Value)
	}
	last := res.RitzPairs[len(res.RitzPairs)-1].Value
	if math.Abs(last-exactMax) > 1e-11 {
		t.Fatalf("expected largest Ritz value %.12f, got %.12f", exactMax, last)
	}
}

func TestGolubKahanLanczosRectangularSVD(t *testing.T) {
	// 6 x 4 rectangular matrix with well-separated singular values
	M := [][]float64{
		{5, 1, 0, 0},
		{1, 4, 1, 0},
		{0, 1, 3, 1},
		{0, 0, 1, 2},
		{0.5, 0, 0, 0.5},
		{0, 0.5, 0.5, 0},
	}
	res, err := Solve(SolveRequest{
		Mode:        "gkl_svd",
		Matrix:      M,
		KrylovSteps: 4,
		NumWanted:   4,
	})
	if err != nil {
		t.Fatalf("Golub-Kahan SVD failed: %v", err)
	}
	if !res.KrylovOrthonormalityVerified || !res.RitzResidualIdentityVerified {
		t.Fatalf("unexpected GKL certificates: %+v", res)
	}
	for i, tr := range res.SingularTriplets {
		if tr.ResidualNorm > 1e-12 {
			t.Fatalf("expected machine-zero full-rank GKL singular residual at %d, got %g", i, tr.ResidualNorm)
		}
	}
}
