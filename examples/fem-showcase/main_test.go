package main

import "testing"

func TestFEMShowcase(t *testing.T) {
	sol, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	if sol.L2Error > 0.025 || sol.CenterValue < 0.97 || sol.EnergyNorm <= 0 {
		t.Fatalf("unexpected FEM solution: %+v", sol)
	}
}
