package main

import "testing"

func TestJohnsonShowcase(t *testing.T) {
	summary, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	if summary["reduced_costs_non_negative_verified"] != true || summary["floyd_warshall_match_verified"] != true {
		t.Fatalf("expected Johnson APSP certificates verified, got %+v", summary)
	}
}
