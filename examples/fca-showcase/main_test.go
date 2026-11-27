package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/fca"
)

func TestFCAShowcaseEndToEnd(t *testing.T) {
	rep, err := runReport()
	if err != nil {
		t.Fatalf("runReport failed: %v", err)
	}
	lat := rep["lattice"].(*fca.ConceptLattice)
	if len(lat.Concepts) < 4 || len(lat.HasseEdges) == 0 {
		t.Fatalf("unexpected concept lattice: %+v", lat)
	}
	closed := rep["closed_root"].([]string)
	if len(closed) != 4 {
		t.Fatalf("expected 4 closed attributes, got %v", closed)
	}
}
