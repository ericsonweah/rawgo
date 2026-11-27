package infogeo

import "testing"

func TestComputeEntropicSinkhornTransportCompanion(t *testing.T) {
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
	rep, err := ComputeEntropicSinkhornTransport(r, c, cost, 0.04, 500)
	if err != nil {
		t.Fatalf("ComputeEntropicSinkhornTransport failed: %v", err)
	}
	if !rep.RowColMarginalsVerified || !rep.StrongDualityGapVerified {
		t.Fatalf("unexpected companion report: %+v", rep)
	}
}
