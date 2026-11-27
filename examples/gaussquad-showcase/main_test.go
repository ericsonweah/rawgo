package main

import "testing"

func TestGaussQuadShowcaseSummary(t *testing.T) {
	summary, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	f := summary["golub_welsch_families"].(map[string]any)
	a := summary["adaptive_gauss_kronrod_g7_k15"].(map[string]any)
	if f["positive_weights_and_sorted_nodes_verified"] != true ||
		f["exact_polynomial_degree_2n_minus_1_verified"] != true ||
		f["orthogonality_gram_identity_verified"] != true {
		t.Fatalf("unexpected families summary: %+v", f)
	}
	if a["kronrod_adaptive_tolerance_verified"] != true {
		t.Fatalf("unexpected adaptive summary: %+v", a)
	}
}
