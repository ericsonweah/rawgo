package main

import "testing"

func TestPararealShowcaseSummary(t *testing.T) {
	summary, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	h := summary["viscous_heat_parareal"].(map[string]any)
	o := summary["stuart_landau_oscillator"].(map[string]any)
	if h["superlinear_defect_contraction_verified"] != true ||
		h["exact_finite_step_termination_at_keq_p_verified"] != true ||
		h["parallel_fine_slice_determinism_verified"] != true ||
		h["analytical_reference_error_verified"] != true {
		t.Fatalf("unexpected viscous_heat_parareal summary: %+v", h)
	}
	if o["superlinear_defect_contraction_verified"] != true ||
		o["exact_finite_step_termination_at_keq_p_verified"] != true {
		t.Fatalf("unexpected stuart_landau_oscillator summary: %+v", o)
	}
}
