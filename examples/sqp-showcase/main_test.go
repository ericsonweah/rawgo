package main

import "testing"

func TestSQPShowcaseSummary(t *testing.T) {
	summary, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	h := summary["hs71"].(map[string]any)
	if h["hessian_spd_verified"] != true || h["primal_dual_feasible_verified"] != true ||
		h["kkt_stationarity_verified"] != true || h["licq_verified"] != true {
		t.Fatalf("unexpected hs71 summary: %+v", h)
	}
}
