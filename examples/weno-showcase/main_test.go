package main

import "testing"

func TestWENOShowcase(t *testing.T) {
	summary, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	if summary["fifth_order_accuracy_verified"] != true || summary["discrete_mass_conservation_verified"] != true || summary["non_oscillatory_shock_verified"] != true {
		t.Fatalf("expected all WENO5 benchmark certificates verified, got %+v", summary)
	}
}
