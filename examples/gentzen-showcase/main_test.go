package main

import "testing"

func TestGentzenShowcaseSummary(t *testing.T) {
	summary, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	h := summary["cut_elimination_hauptsatz"].(map[string]any)
	p := summary["peirce_lk_vs_lj"].(map[string]any)
	c := summary["maehara_craig_interpolation"].(map[string]any)
	if h["cut_free_hauptsatz_verified"] != true || h["subformula_property_verified"] != true {
		t.Fatalf("unexpected hauptsatz summary: %+v", h)
	}
	if p["lk_provable"] != true || p["lj_provable"] != false || p["kripke_countermodel_verified"] != true {
		t.Fatalf("unexpected peirce summary: %+v", p)
	}
	if c["craig_interpolant_vocabulary_verified"] != true || c["truth_table_semantic_soundness_verified"] != true {
		t.Fatalf("unexpected craig summary: %+v", c)
	}
}
