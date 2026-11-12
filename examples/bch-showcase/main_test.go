package main

import "testing"

func TestBCHShowcaseSummary(t *testing.T) {
	summary, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	b15 := summary["bch_15_7_2"].(map[string]any)
	if b15["generator_roots_zero_verified"] != true || b15["systematic_codeword_divisible_verified"] != true ||
		b15["berlekamp_massey_degree_bound_verified"] != true || b15["chien_root_count_matches_locator_verified"] != true ||
		b15["all_up_to_t_errors_corrected_verified"] != true {
		t.Fatalf("unexpected bch_15_7_2 summary: %+v", b15)
	}
	b63 := summary["bch_63_45_3"].(map[string]any)
	if b63["all_up_to_t_errors_corrected_verified"] != true {
		t.Fatalf("unexpected bch_63_45_3 summary: %+v", b63)
	}
}
