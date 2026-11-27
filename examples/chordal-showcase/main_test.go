package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/chordal"
)

func TestChordalShowcase(t *testing.T) {
	edges := []chordal.Edge{{U: 0, V: 1}, {U: 1, V: 2}, {U: 0, V: 2}}
	rep, err := chordal.AnalyzeChordalGraph(3, edges)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !rep.IsChordal || rep.ChromaticNumberChi != 3 {
		t.Fatalf("expected triangle to be chordal with chi=3, got %+v", rep)
	}
}
