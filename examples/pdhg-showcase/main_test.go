package main

import "testing"

func TestPDHGShowcaseSummary(t *testing.T) {
	summary, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	rof := summary["rof_2d_tv"].(map[string]any)
	if rof["step_size_stability_verified"] != true || rof["primal_dual_gap_verified"] != true ||
		rof["ergodic_monotone_sublinear_verified"] != true || rof["kkt_saddle_point_verified"] != true {
		t.Fatalf("unexpected rof_2d_tv summary: %+v", rof)
	}
	l1 := summary["l1_tv_2d_outlier"].(map[string]any)
	if l1["step_size_stability_verified"] != true || l1["primal_dual_gap_verified"] != true ||
		l1["kkt_saddle_point_verified"] != true {
		t.Fatalf("unexpected l1_tv_2d_outlier summary: %+v", l1)
	}
}
