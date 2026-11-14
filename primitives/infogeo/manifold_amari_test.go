package infogeo

import (
	"math"
	"testing"
)

func TestSPDGeodesicAffineInvarianceAndMultivariateGaussianDivergences(t *testing.T) {
	cov1 := [][]float64{
		{2.0, 0.6},
		{0.6, 1.5},
	}
	cov2 := [][]float64{
		{5.0, -1.2},
		{-1.2, 3.0},
	}

	dOrig, err := FisherRaoDistanceSPD(cov1, cov2)
	if err != nil {
		t.Fatalf("FisherRaoDistanceSPD failed: %v", err)
	}

	// Verify GL(2) Congruence / Affine Invariance: d_FR(A cov1 A^T, A cov2 A^T) == d_FR(cov1, cov2)!
	A := [][]float64{
		{1.7, -0.9},
		{0.4, 2.3},
	}
	AT := [][]float64{
		{1.7, 0.4},
		{-0.9, 2.3},
	}
	cov1A := matMulDense(matMulDense(A, cov1), AT)
	cov2A := matMulDense(matMulDense(A, cov2), AT)
	dCong, err := FisherRaoDistanceSPD(cov1A, cov2A)
	if err != nil {
		t.Fatalf("FisherRaoDistanceSPD congruence failed: %v", err)
	}
	if math.Abs(dOrig-dCong) > 1e-10 {
		t.Fatalf("expected GL(d) affine invariance dOrig=%.12f == dCong=%.12f", dOrig, dCong)
	}

	// Verify geodesic midpoint cov1 #_{0.5} cov2 halves distance exactly!
	mid, err := GeodesicInterpolateSPD(cov1, cov2, 0.5)
	if err != nil {
		t.Fatalf("GeodesicInterpolateSPD failed: %v", err)
	}
	d1, _ := FisherRaoDistanceSPD(cov1, mid)
	d2, _ := FisherRaoDistanceSPD(mid, cov2)
	if math.Abs(d1-0.5*dOrig) > 1e-10 || math.Abs(d2-0.5*dOrig) > 1e-10 {
		t.Fatalf("expected geodesic midpoint distances %.10f, got (%.10f, %.10f)", 0.5*dOrig, d1, d2)
	}

	divRep, err := DivergencesMultivariateGaussian(
		MultivariateGaussianPoint{Mean: []float64{0.0, 1.0}, Cov: cov1},
		MultivariateGaussianPoint{Mean: []float64{1.5, -0.5}, Cov: cov2},
	)
	if err != nil {
		t.Fatalf("DivergencesMultivariateGaussian failed: %v", err)
	}
	if divRep.KLForward <= 0 || divRep.KLReverse <= 0 ||
		math.Abs(divRep.JeffreysDivergence-(divRep.KLForward+divRep.KLReverse)) > 1e-12 ||
		divRep.BhattacharyyaDistance <= 0 {
		t.Fatalf("unexpected multivariate divergence report: %+v", divRep)
	}
}

func TestAmariLegendrePythagoreanTheoremAndNaturalGradientInvariance(t *testing.T) {
	p := []float64{0.15, 0.35, 0.30, 0.20}
	r := []float64{0.45, 0.15, 0.25, 0.15}
	feature := []float64{-1.0, 0.0, 1.5, 3.0}

	pyth, err := VerifyAmariLegendrePythagoreanSimplex(p, r, feature)
	if err != nil {
		t.Fatalf("VerifyAmariLegendrePythagoreanSimplex failed: %v", err)
	}
	if !pyth.PythagoreanTheoremHolds {
		t.Fatalf("expected Amari Generalized Pythagorean Theorem KL(p||r)=KL(p||q*)+KL(q*||r) to hold, got %+v", pyth)
	}

	natRep, err := CompareNaturalVsEuclideanGaussianFit(
		GaussianManifoldPoint{Mu: -2.0, Sigma: 0.12},
		GaussianManifoldPoint{Mu: 3.5, Sigma: 2.0},
		45,
	)
	if err != nil {
		t.Fatalf("CompareNaturalVsEuclideanGaussianFit failed: %v", err)
	}
	if !natRep.CoordinateInvarianceVerified || !natRep.NaturalStrictlyFasterVerified {
		t.Fatalf("expected coordinate invariance and rapid natural gradient convergence, got %+v", natRep)
	}
}

func BenchmarkMultivariateGaussianInformationGeometry(b *testing.B) {
	p := MultivariateGaussianPoint{
		Mean: []float64{0, 1, -1},
		Cov:  [][]float64{{2.0, 0.4, 0.1}, {0.4, 1.5, -0.2}, {0.1, -0.2, 1.8}},
	}
	q := MultivariateGaussianPoint{
		Mean: []float64{1, -0.5, 0.5},
		Cov:  [][]float64{{3.0, -0.5, 0.3}, {-0.5, 2.2, 0.4}, {0.3, 0.4, 1.2}},
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := DivergencesMultivariateGaussian(p, q); err != nil {
			b.Fatal(err)
		}
	}
}
