package infogeo

import (
	"math"
	"testing"
)

func TestFisherRaoGeodesicAlphaDivergenceAndAmariNaturalGradient(t *testing.T) {
	// 1. Gaussian manifold Fisher-Rao geodesic distance and Natural Gradient convergence
	p0 := GaussianManifoldPoint{Mu: 0.0, Sigma: 1.0}
	pTarget := GaussianManifoldPoint{Mu: 3.0, Sigma: 2.0}
	dFR, err := FisherRaoDistanceGaussian(p0, pTarget)
	if err != nil || dFR <= 0 {
		t.Fatalf("FisherRaoDistanceGaussian failed: d=%f err=%v", dFR, err)
	}

	// Optimize KL(N(muTarget, sigmaTarget^2) || N(mu, sigma^2)) using Amari Natural Gradient
	cur := p0
	for step := 0; step < 60; step++ {
		s2 := cur.Sigma * cur.Sigma
		s3 := s2 * cur.Sigma
		gradMu := (cur.Mu - pTarget.Mu) / s2
		gradSigma := 1.0/cur.Sigma - (pTarget.Sigma*pTarget.Sigma+(pTarget.Mu-cur.Mu)*(pTarget.Mu-cur.Mu))/s3
		cur, _, err = NaturalGradientStepGaussian(cur, gradMu, gradSigma, 0.25, 1e-6)
		if err != nil {
			t.Fatalf("NaturalGradientStepGaussian failed: %v", err)
		}
	}
	if math.Abs(cur.Mu-pTarget.Mu) > 1e-3 || math.Abs(cur.Sigma-pTarget.Sigma) > 1e-3 {
		t.Fatalf("expected Amari Natural Gradient to converge to (%f, %f), got (%f, %f)",
			pTarget.Mu, pTarget.Sigma, cur.Mu, cur.Sigma)
	}

	// 2. Categorical simplex Fisher-Rao geodesic midpoint and alpha-divergence
	p := []float64{0.7, 0.2, 0.1}
	q := []float64{0.1, 0.3, 0.6}
	distPQ, err := FisherRaoDistanceSimplex(p, q)
	if err != nil || distPQ <= 0 {
		t.Fatalf("FisherRaoDistanceSimplex failed: %v", err)
	}
	mid, err := GeodesicInterpolateSimplex(p, q, 0.5)
	if err != nil {
		t.Fatalf("GeodesicInterpolateSimplex failed: %v", err)
	}
	d1, _ := FisherRaoDistanceSimplex(p, mid)
	d2, _ := FisherRaoDistanceSimplex(mid, q)
	if math.Abs(d1-0.5*distPQ) > 1e-6 || math.Abs(d2-0.5*distPQ) > 1e-6 {
		t.Fatalf("expected geodesic midpoint to bisect Fisher-Rao distance %.6f into %.6f + %.6f", distPQ, d1, d2)
	}

	// Verify duality of Amari alpha-divergence: D^{(alpha)}(p || q) == D^{(-alpha)}(q || p)
	dPos, err := AlphaDivergence(p, q, 0.5)
	if err != nil {
		t.Fatalf("AlphaDivergence(+0.5) failed: %v", err)
	}
	dNeg, err := AlphaDivergence(q, p, -0.5)
	if err != nil {
		t.Fatalf("AlphaDivergence(-0.5) failed: %v", err)
	}
	if math.Abs(dPos-dNeg) > 1e-9 {
		t.Fatalf("expected alpha-divergence duality D^{(0.5)}(p||q)=%.8f == D^{(-0.5)}(q||p)=%.8f", dPos, dNeg)
	}
}
