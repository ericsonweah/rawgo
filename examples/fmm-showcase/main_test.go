package main

import "testing"

func TestFMMShowcaseSummary(t *testing.T) {
	summary, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	plume := summary["clustered_dipole_plume"].(map[string]any)
	if plume["well_separated_criterion_verified"] != true ||
		plume["spectral_exponential_truncation_decay_verified"] != true ||
		plume["direct_nbody_relative_error_verified"] != true ||
		plume["zero_net_force_newton_third_law_verified"] != true {
		t.Fatalf("unexpected clustered_dipole_plume summary: %+v", plume)
	}
	conv := summary["order_p_convergence"].(map[string]any)
	if conv["spectral_exponential_truncation_decay_verified"] != true {
		t.Fatalf("unexpected order_p_convergence summary: %+v", conv)
	}
}
