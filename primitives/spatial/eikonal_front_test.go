package spatial

import "testing"

func TestSolveSpatialEikonalFastMarching2D(t *testing.T) {
	speed := make([][]float64, 11)
	for y := 0; y < 11; y++ {
		speed[y] = make([]float64, 11)
		for x := 0; x < 11; x++ {
			speed[y][x] = 1.0 + 0.1*float64(x+y)
		}
	}
	rep, err := SolveSpatialEikonalFastMarching2D(speed, 0.2, 1, 1, 9, 9)
	if err != nil {
		t.Fatalf("SolveSpatialEikonalFastMarching2D failed: %v", err)
	}
	if !rep.CausalityMonotonicityVerified || !rep.UpwindEikonalResidualVerified || !rep.GeodesicMonotoneDescentVerified {
		t.Fatalf("expected spatial Eikonal invariants verified, got %+v", rep)
	}
}
