package main

import "testing"

func TestGomoryShowcaseSummary(t *testing.T) {
	summary, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	p := summary["chvatal_gomory_polytope"].(map[string]any)
	if p["solved_purely_by_root_cuts"] != true || p["all_cuts_valid_for_optimum_verified"] != true || p["global_integer_optimum_verified"] != true {
		t.Fatalf("unexpected chvatal_gomory_polytope summary: %+v", p)
	}
}
