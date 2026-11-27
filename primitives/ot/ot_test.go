package ot

import (
	"math"
	"testing"
)

func TestSinkhornOptimalTransportWassersteinBarycenterAndFisherRao(t *testing.T) {
	// 1. 1D grid cost matrix C_{ij} = |i - j| for i,j in 0..4
	n := 5
	coords := []float64{0, 1, 2, 3, 4}
	cost := make([][]float64, n)
	for i := 0; i < n; i++ {
		cost[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			cost[i][j] = math.Abs(coords[i] - coords[j])
		}
	}

	// Dirac delta at index 0 vs Dirac delta at index 4 -> exact W1 = 4.0
	a := []float64{1, 0, 0, 0, 0}
	b := []float64{0, 0, 0, 0, 1}
	w1, err := ExactWasserstein1D(a, b, coords)
	if err != nil || math.Abs(w1-4.0) > 1e-6 {
		t.Fatalf("expected ExactWasserstein1D=4.0, got %.6f (err=%v)", w1, err)
	}

	sink, err := SinkhornOptimalTransport(a, b, cost, 0.05, 400, 1e-9)
	if err != nil {
		t.Fatalf("SinkhornOptimalTransport failed: %v", err)
	}
	if math.Abs(sink.TransportCost-4.0) > 1e-2 || sink.MarginalError > 1e-6 {
		t.Fatalf("expected Sinkhorn TransportCost ≈ 4.0, got %.6f (margErr=%.2e)", sink.TransportCost, sink.MarginalError)
	}

	// 2. Wasserstein Barycenter of two peaks at index 0 and index 4 with 50/50 weights -> peak at index 2!
	sqCost := make([][]float64, n)
	for i := 0; i < n; i++ {
		sqCost[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			d := coords[i] - coords[j]
			sqCost[i][j] = d * d
		}
	}
	bary, err := WassersteinBarycenter([][]float64{a, b}, []float64{0.5, 0.5}, sqCost, 0.15, 250)
	if err != nil {
		t.Fatalf("WassersteinBarycenter failed: %v", err)
	}
	// Unlike Euclidean average (which has two modes at 0 and 4 and 0 mass at index 2),
	// the displacement Wasserstein barycenter concentrates mass at the midpoint index 2!
	if bary[2] < bary[0] || bary[2] < bary[4] || bary[2] < 0.45 {
		t.Fatalf("expected Wasserstein barycenter mode at midpoint index 2, got %v", bary)
	}

	// 3. Fisher-Rao Geodesic Distance & Natural Gradient
	dSelf, _ := FisherRaoGeodesicDistance([]float64{0.2, 0.8}, []float64{0.2, 0.8})
	if dSelf > 1e-6 {
		t.Fatalf("expected d_FR(p, p) = 0, got %f", dSelf)
	}
	dOrth, _ := FisherRaoGeodesicDistance([]float64{1, 0}, []float64{0, 1})
	if math.Abs(dOrth-math.Pi) > 1e-3 {
		t.Fatalf("expected orthogonal simplex corners to have Fisher-Rao distance pi, got %f", dOrth)
	}

	updated, err := NaturalGradientCategoricalStep([]float64{0.5, 0.5}, []float64{-2.0, 2.0}, 0.5)
	if err != nil || updated[0] <= 0.85 {
		t.Fatalf("expected natural gradient step to shift mass toward low-loss coordinate 0, got %v", updated)
	}
}
