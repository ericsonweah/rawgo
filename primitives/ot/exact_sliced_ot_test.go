package ot

import (
	"math"
	"testing"
)

func TestExact1DWassersteinMcCannGeodesicAndBarycenter(t *testing.T) {
	// Shift mu = N-like discrete {-4, -3, -2} with weights {0.25, 0.5, 0.25}
	// to   nu = {+2, +3, +4} with weights {0.25, 0.5, 0.25}: pure translation by +6 => W_2 == 6.0 exactly!
	x := []float64{-4, -3, -2}
	w := []float64{0.25, 0.50, 0.25}
	y := []float64{2, 3, 4}

	res, err := ExactWasserstein1DP(x, w, y, w, 2.0)
	if err != nil {
		t.Fatalf("ExactWasserstein1DP failed: %v", err)
	}
	if !res.MarginalVerified || math.Abs(res.WassersteinDist-6.0) > 1e-12 {
		t.Fatalf("expected exact W_2=6.0, got %.12f (verified=%v)", res.WassersteinDist, res.MarginalVerified)
	}

	// McCann midpoint t = 0.5 MUST lie at {-1, 0, +1} with W_2(mu, mu_0.5) == 3.0 and W_2(mu_0.5, nu) == 3.0!
	midX, midW, err := McCannDisplacement1D(res.Edges, 0.5)
	if err != nil {
		t.Fatalf("McCannDisplacement1D failed: %v", err)
	}
	dLeft, _ := ExactWasserstein1DP(x, w, midX, midW, 2.0)
	dRight, _ := ExactWasserstein1DP(midX, midW, y, w, 2.0)
	if math.Abs(dLeft.WassersteinDist-3.0) > 1e-12 || math.Abs(dRight.WassersteinDist-3.0) > 1e-12 {
		t.Fatalf("expected constant-speed geodesic midpoint distances (3.0, 3.0), got (%.12f, %.12f)",
			dLeft.WassersteinDist, dRight.WassersteinDist)
	}

	// Exact 1D Wasserstein-2 barycenter preserves variance (= 0.5) centered at 0,
	// whereas Euclidean mixture 0.5*mu + 0.5*nu has bloated bimodal variance 0.5 + 3^2 = 9.5!
	bCoords, bMass, fObj, err := ExactWasserstein2Barycenter1D(
		[][]float64{x, y},
		[][]float64{w, w},
		[]float64{0.5, 0.5},
		512,
	)
	if err != nil {
		t.Fatalf("ExactWasserstein2Barycenter1D failed: %v", err)
	}
	mean, variance := 0.0, 0.0
	for i := range bCoords {
		mean += bMass[i] * bCoords[i]
	}
	for i := range bCoords {
		d := bCoords[i] - mean
		variance += bMass[i] * d * d
	}
	if math.Abs(mean) > 1e-12 || math.Abs(variance-0.5) > 1e-6 || math.Abs(fObj-9.0) > 1e-6 {
		t.Fatalf("expected barycenter mean=0, var=0.5, FrechetObj=0.5*3^2+0.5*3^2=9.0; got mean=%.8f var=%.8f obj=%.8f",
			mean, variance, fObj)
	}
}

func TestExactKantorovichNetworkSimplexZeroDualityGap(t *testing.T) {
	a := []float64{0.20, 0.35, 0.15, 0.30}
	b := []float64{0.10, 0.25, 0.40, 0.15, 0.10}
	cost := [][]float64{
		{2.4, 5.1, 1.8, 7.2, 4.0},
		{3.9, 1.2, 4.5, 2.8, 6.1},
		{6.0, 3.3, 2.1, 1.5, 3.7},
		{1.7, 4.8, 5.6, 3.1, 0.9},
	}

	exact, err := SolveExactKantorovichOT(a, b, cost)
	if err != nil {
		t.Fatalf("SolveExactKantorovichOT failed: %v", err)
	}
	if !exact.PrimalFeasibleVerified || !exact.DualFeasibleVerified ||
		!exact.ComplementarySlackVerified || !exact.ZeroDualityGapVerified {
		t.Fatalf("expected all exact KKT & zero-duality-gap certificates to hold, got %+v", exact)
	}

	// Verify entropic Sinkhorn sharp cost converges down toward exact unregularized Kantorovich cost!
	sink, err := SinkhornOptimalTransport(a, b, cost, 0.02, 1500, 1e-11)
	if err != nil {
		t.Fatalf("SinkhornOptimalTransport failed: %v", err)
	}
	if sink.TransportCost+1e-9 < exact.PrimalCost || sink.TransportCost-exact.PrimalCost > 0.02 {
		t.Fatalf("expected sharp Sinkhorn cost %.8f >= exact Kantorovich LP cost %.8f within O(eps)",
			sink.TransportCost, exact.PrimalCost)
	}
}

func TestSlicedWassersteinDistance3DShift(t *testing.T) {
	// Pure translation in R^3 by vector delta = (3, 4, 0) (||delta||_2 = 5):
	// For any projection direction u in S^2, W_2(u_# X, u_# (X + delta)) = |<u, delta>|.
	// Thus SW_2^2(X, X + delta) = E_{u ~ Unif(S^2)}[<u, delta>^2] = ||delta||_2^2 / 3 = 25 / 3 => SW_2 = 5 / sqrt(3)!
	cloudX := [][]float64{
		{-1, 0, 1},
		{0, 2, -1},
		{1, -1, 0},
		{2, 1, 2},
	}
	cloudY := make([][]float64, len(cloudX))
	for i, pt := range cloudX {
		cloudY[i] = []float64{pt[0] + 3.0, pt[1] + 4.0, pt[2]}
	}
	sw2, err := SlicedWassersteinDistance(cloudX, cloudY, nil, nil, 2.0, 256)
	if err != nil {
		t.Fatalf("SlicedWassersteinDistance failed: %v", err)
	}
	expected := 5.0 / math.Sqrt(3.0)
	if math.Abs(sw2-expected) > 0.05 {
		t.Fatalf("expected 3D SW_2 ~= 5/sqrt(3) = %.6f, got %.6f", expected, sw2)
	}
}

func BenchmarkSolveExactKantorovichOT(b *testing.B) {
	p := []float64{0.12, 0.18, 0.08, 0.22, 0.15, 0.10, 0.09, 0.06}
	q := []float64{0.07, 0.14, 0.19, 0.11, 0.16, 0.13, 0.12, 0.08}
	cost := CostMatrix1D(8, 8, 2.0)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SolveExactKantorovichOT(p, q, cost); err != nil {
			b.Fatal(err)
		}
	}
}
