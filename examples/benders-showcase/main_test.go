package main

import "testing"

func TestBendersShowcaseSummary(t *testing.T) {
	summary, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	f := summary["stochastic_facility_milp"].(map[string]any)
	if f["monotone_lower_bounds_verified"] != true || f["zero_optimality_gap_verified"] != true ||
		f["monolithic_equivalence_verified"] != true {
		t.Fatalf("unexpected stochastic_facility_milp summary: %+v", f)
	}
}
