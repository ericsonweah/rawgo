package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/kalmansmooth"
)

func TestKalmanSmoothShowcase(t *testing.T) {
	obs := []float64{0.0, 1.1, 1.9, 3.1, 4.0, 5.1}
	res, err := kalmansmooth.RunRTSSmoother2D(obs, 1.0, 0.05, 0.25)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.VarianceReductionPc <= 10.0 {
		t.Fatalf("expected >10%% variance reduction, got %.2f%%", res.VarianceReductionPc)
	}
}
