package main

import "testing"

func TestRiccatiShowcase(t *testing.T) {
	summary, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	if summary["care_hurwitz_verified"] != true || summary["care_bellman_verified"] != true ||
		summary["dare_schur_verified"] != true || summary["dare_bellman_verified"] != true {
		t.Fatalf("expected all CARE & DARE showcase certificates verified, got %+v", summary)
	}
}
