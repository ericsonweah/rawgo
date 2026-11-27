package main

import "testing"

func TestChowLiuShowcase(t *testing.T) {
	summary, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	if summary["chow_liu_kl_decomposition_verified"] != true ||
		summary["global_min_kl_cayley_tree_verified"] != true ||
		summary["exact_pearl_belief_propagation_verified"] != true {
		t.Fatalf("expected all Chow-Liu showcase certificates verified, got %+v", summary)
	}
}
