package lbm

import (
	"math"
	"testing"
)

func TestSimulateD2Q9ObstacleFlowAndConservation(t *testing.T) {
	W, H := 24, 12
	obs := make([][]bool, H)
	for y := 0; y < H; y++ {
		obs[y] = make([]bool, W)
		if y == 0 || y == H-1 {
			for x := 0; x < W; x++ {
				obs[y][x] = true // channel walls
			}
		}
	}
	// Cylinder obstacle at (6, 5..6)
	obs[5][6] = true
	obs[6][6] = true

	res, err := SimulateD2Q9(Config{
		Width:      W,
		Height:     H,
		Tau:        0.8,
		ForceX:     1e-4,
		Steps:      80,
		Obstacles:  obs,
		InitialRho: 1.0,
	})
	if err != nil {
		t.Fatalf("SimulateD2Q9 failed: %v", err)
	}
	if res.MassDrift > 1e-9 {
		t.Fatalf("expected strict mass conservation, got drift=%g", res.MassDrift)
	}
	if res.MeanUx <= 0 {
		t.Fatalf("expected positive mean axial velocity, got %f", res.MeanUx)
	}
	if res.MaxAbsVorticity <= 0 {
		t.Fatalf("expected non-zero vorticity curl in channel/wake, got %f", res.MaxAbsVorticity)
	}
	if res.DarcyPermeability <= 0 || math.IsNaN(res.DarcyPermeability) {
		t.Fatalf("expected positive Darcy permeability, got %f", res.DarcyPermeability)
	}
}
