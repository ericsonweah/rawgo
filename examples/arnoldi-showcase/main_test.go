package main

import "testing"

func TestArnoldiShowcase(t *testing.T) {
	summary, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	if summary["arnoldi_relation_verified"] != true || summary["linear_system_converged_verified"] != true || summary["ritz_trace_invariant_verified"] != true {
		t.Fatalf("expected Arnoldi/GMRES showcase certificates verified, got %+v", summary)
	}
}
