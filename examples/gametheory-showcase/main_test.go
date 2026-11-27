package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/gametheory"
)

func TestGameTheoryShowcase(t *testing.T) {
	rps := [][]float64{
		{0, -1, 1},
		{1, 0, -1},
		{-1, 1, 0},
	}
	eq, err := gametheory.SolveZeroSumRegretMatching(rps, 5000)
	if err != nil {
		t.Fatalf("SolveZeroSumRegretMatching failed: %v", err)
	}
	if eq.Exploitability > 0.03 {
		t.Fatalf("expected low exploitability, got %.5f", eq.Exploitability)
	}
}
