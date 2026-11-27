package main

import "testing"

func TestBronKerboschShowcaseSummary(t *testing.T) {
	summary, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	mm := summary["moon_moser_k333"].(map[string]any)
	if mm["maximal_clique_count"] != 27 || mm["all_cliques_complete_verified"] != true ||
		mm["all_cliques_maximal_verified"] != true || mm["degeneracy_bound_verified"] != true ||
		mm["max_weight_global_optimum_verified"] != true || mm["chromatic_upper_bound_verified"] != true {
		t.Fatalf("unexpected moon_moser_k333 summary: %+v", mm)
	}
	mw := summary["weighted_complement_mwis"].(map[string]any)
	if mw["max_weight_global_optimum_verified"] != true {
		t.Fatalf("unexpected weighted_complement_mwis summary: %+v", mw)
	}
}
