package main

import (
	"math"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/ergodic"
)

func TestErgodicShowcase(t *testing.T) {
	p := [][]float64{
		{0.6, 0.4},
		{0.2, 0.8},
	}
	rep, err := ergodic.AnalyzeMarkovChainErgodicity(p, 1e-3)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Stationary distribution for [0.6, 0.4; 0.2, 0.8] is [1/3, 2/3]
	if math.Abs(rep.StationaryDistribution[0]-1.0/3.0) > 1e-4 {
		t.Fatalf("expected pi[0]=1/3, got %.6f", rep.StationaryDistribution[0])
	}
}
