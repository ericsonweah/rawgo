package main

import "testing"

func TestIMEXShowcaseSummary(t *testing.T) {
	summary, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	b := summary["viscous_burgers_cole_hopf"].(map[string]any)
	if b["coupled_tableau_order_verified"] != true || b["implicit_l_stability_verified"] != true ||
		b["shared_stage_lu_verified"] != true || b["target_accuracy_verified"] != true {
		t.Fatalf("unexpected viscous_burgers_cole_hopf summary: %+v", b)
	}
}
