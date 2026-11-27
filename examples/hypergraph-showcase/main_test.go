package main

import "testing"

func TestHypergraphShowcase(t *testing.T) {
	res, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	if len(res.MinimalTransversals) != 7 || res.MinHittingSetSize != 3 || res.HasPropertyB2Color {
		t.Fatalf("unexpected Fano hypergraph analysis: %+v", res)
	}
}
