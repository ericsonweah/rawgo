package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/treewidth"
)

func TestTreewidthShowcase(t *testing.T) {
	edges := []treewidth.Edge{{U: 0, V: 1}, {U: 1, V: 2}, {U: 2, V: 3}}
	td, err := treewidth.BuildTreeDecomposition(4, edges)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if td.Width != 1 || !td.ValidRunningIntersection {
		t.Fatalf("expected treewidth 1 for path graph, got %+v", td)
	}
}
