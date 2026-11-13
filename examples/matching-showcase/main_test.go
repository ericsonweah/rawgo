package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/matching"
)

func TestMatchingShowcase(t *testing.T) {
	edges := []matching.Edge{{U: 0, V: 1}, {U: 1, V: 2}, {U: 2, V: 0}, {U: 2, V: 3}}
	res, err := matching.SolveEdmondsBlossomMatching(4, edges)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsPerfect || res.Cardinality != 2 {
		t.Fatalf("expected perfect matching of size 2, got %+v", res)
	}
}
