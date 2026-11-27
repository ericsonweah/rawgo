package main

import "testing"

func TestLOBPCGShowcaseSummary(t *testing.T) {
	summary, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	f := summary["fem_rod_generalized"].(map[string]any)
	if f["preconditioned_faster_verified"] != true || f["dense_oracle_verified"] != true {
		t.Fatalf("unexpected fem_rod_generalized summary: %+v", f)
	}
}
