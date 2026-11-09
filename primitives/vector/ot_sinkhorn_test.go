package vector

import (
	"math"
	"testing"
)

func TestSinkhornDocumentMoverDistanceInVector(t *testing.T) {
	vecsA := [][]float64{
		{0.0, 0.0},
		{1.0, 0.0},
	}
	vecsB := [][]float64{
		{0.0, 2.0},
		{1.0, 2.0},
	}
	weightsA := []float64{0.5, 0.5}
	weightsB := []float64{0.5, 0.5}

	res, err := ComputeSinkhornWordMoverDistance(vecsA, weightsA, vecsB, weightsB, 0.02, 1000)
	if err != nil {
		t.Fatalf("ComputeSinkhornWordMoverDistance failed: %v", err)
	}
	if !res.Converged {
		t.Fatalf("expected Sinkhorn WMD to converge, marginalErr=%e", res.MarginalError)
	}
	// Optimal transport pairs (0,0)->(0,2) at distance 2 and (1,0)->(1,2) at distance 2 => total cost 2.0
	if math.Abs(res.Distance-2.0) > 1e-2 {
		t.Fatalf("expected WMD ~ 2.0, got %.6f", res.Distance)
	}
}
