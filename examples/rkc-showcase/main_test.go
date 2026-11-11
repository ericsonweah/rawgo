package main

import "testing"

func TestRKCShowcaseSummary(t *testing.T) {
	summary, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	h := summary["heat_2d_256_states"].(map[string]any)
	if h["zero_matrix_factorizations_verified"] != true || h["chebyshev_order_and_damping_verified"] != true ||
		h["target_accuracy_verified"] != true {
		t.Fatalf("unexpected heat_2d_256_states summary: %+v", h)
	}
}
