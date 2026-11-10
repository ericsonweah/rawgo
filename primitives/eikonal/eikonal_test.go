package eikonal

import (
	"math"
	"testing"
)

func TestSolveEikonalFMM2DPlanarAndPointWavefronts(t *testing.T) {
	// 1. Planar wavefront seeded along x = 0 with uniform speed F = 2.0 and dx = 0.25 -> exact T(x,y) = x * dx / F
	w, h := 13, 9
	var planarSeeds []GridPoint
	for y := 0; y < h; y++ {
		planarSeeds = append(planarSeeds, GridPoint{X: 0, Y: y, T: 0})
	}
	speed := make([][]float64, h)
	for y := 0; y < h; y++ {
		speed[y] = make([]float64, w)
		for x := 0; x < w; x++ {
			speed[y][x] = 2.0
		}
	}
	planarRes, err := SolveEikonalFMM2D(EikonalRequest{
		Width:       w,
		Height:      h,
		GridSpacing: 0.25,
		SpeedField:  speed,
		Seeds:       planarSeeds,
		TargetX:     w - 1,
		TargetY:     h / 2,
	})
	if err != nil {
		t.Fatalf("SolveEikonalFMM2D (planar) failed: %v", err)
	}
	wantT := float64(w-1) * 0.25 / 2.0 // 12 * 0.25 / 2 = 1.5
	if math.Abs(planarRes.TargetArrivalTime-wantT) > 1e-12 {
		t.Fatalf("expected exact planar arrival time %f, got %f", wantT, planarRes.TargetArrivalTime)
	}
	if !planarRes.CausalityMonotonicityVerified || !planarRes.UpwindEikonalResidualVerified || !planarRes.GeodesicMonotoneDescentVerified {
		t.Fatalf("expected Eikonal planar invariants verified, got %+v", planarRes)
	}

	// 2. Heterogeneous refractive-index lens point source
	lensSpeed := make([][]float64, 15)
	for y := 0; y < 15; y++ {
		lensSpeed[y] = make([]float64, 15)
		for x := 0; x < 15; x++ {
			r2 := float64((x-7)*(x-7)+(y-7)*(y-7)) / 25.0
			lensSpeed[y][x] = 1.0 + 0.5*math.Exp(-r2)
		}
	}
	pointRes, err := SolveEikonalFMM2D(EikonalRequest{
		Width:       15,
		Height:      15,
		GridSpacing: 0.1,
		SpeedField:  lensSpeed,
		Seeds:       []GridPoint{{X: 1, Y: 1, T: 0}},
		TargetX:     13,
		TargetY:     13,
	})
	if err != nil {
		t.Fatalf("SolveEikonalFMM2D (point source) failed: %v", err)
	}
	if !pointRes.CausalityMonotonicityVerified || !pointRes.UpwindEikonalResidualVerified || !pointRes.GeodesicMonotoneDescentVerified {
		t.Fatalf("expected Eikonal point-source invariants verified, got %+v", pointRes)
	}
}
