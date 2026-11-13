package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/copula"
)

func TestCopulaShowcase(t *testing.T) {
	x := []float64{1, 2, 3, 4, 5, 6, 7, 8}
	y := []float64{2, 4, 5, 8, 10, 12, 15, 20}
	rep, err := copula.FitArchimedeanAndGaussianCopulas(x, y, 0.90)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rep.Gumbel.TailRiskAmplifier <= 1.5 {
		t.Fatalf("expected tail risk amplifier > 1.5, got %.4f", rep.Gumbel.TailRiskAmplifier)
	}
}
