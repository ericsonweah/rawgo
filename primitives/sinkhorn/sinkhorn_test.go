package sinkhorn

import "testing"

func TestComputeSinkhornTransportAndWassersteinBarycenter(t *testing.T) {
	n := 5
	cost := make([][]float64, n)
	for i := 0; i < n; i++ {
		cost[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			d := float64(i-j) / float64(n-1)
			cost[i][j] = d * d
		}
	}
	r := []float64{0.55, 0.30, 0.10, 0.03, 0.02}
	c := []float64{0.02, 0.03, 0.10, 0.30, 0.55}

	res, err := ComputeSinkhornTransport(TransportRequest{
		SourceMarginal:       r,
		TargetMarginal:       c,
		CostMatrix:           cost,
		Epsilon:              0.04,
		MaxIterations:        500,
		Tolerance:            1e-10,
		BarycenterHistograms: [][]float64{r, c},
		BarycenterWeights:    []float64{0.5, 0.5},
	})
	if err != nil {
		t.Fatalf("ComputeSinkhornTransport failed: %v", err)
	}
	if !res.RowColMarginalsVerified || !res.StrongDualityGapVerified || !res.BarycenterNormalizedVerified {
		t.Fatalf("expected all Sinkhorn marginal, strong duality, and barycenter invariants verified, got %+v", res)
	}
	// Symmetric midpoint barycenter of left-peaked r and right-peaked c must peak at center index 2
	if len(res.WassersteinBarycenter) != 5 || res.WassersteinBarycenter[2] <= res.WassersteinBarycenter[0] || res.WassersteinBarycenter[2] <= res.WassersteinBarycenter[4] {
		t.Fatalf("expected midpoint Wasserstein barycenter to peak at center index 2, got %v", res.WassersteinBarycenter)
	}
}
