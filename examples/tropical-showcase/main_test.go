package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/tropical"
)

func TestTropicalShowcase(t *testing.T) {
	minAdj := [][]float64{
		{tropical.PosInf, 2},
		{4, tropical.PosInf},
	}
	maxAdj := [][]float64{
		{tropical.NegInf, 2},
		{4, tropical.NegInf},
	}
	rep, err := tropical.AnalyzeTropicalSystem(minAdj, maxAdj)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rep.MinMeanCycleWeight != 3.0 || rep.MaxMeanCycleWeight != 3.0 {
		t.Fatalf("expected mean cycle weight 3.0, got %+v", rep)
	}
}
