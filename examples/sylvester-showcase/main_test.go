package main

import "testing"

func TestSylvesterShowcaseSummary(t *testing.T) {
	summary, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	c := summary["continuous_observer_sylvester"].(map[string]any)
	d := summary["discrete_stein_sylvester"].(map[string]any)
	if c["schur_orthogonality_verified"] != true || c["sylvester_residual_verified"] != true ||
		c["kronecker_cross_check_verified"] != true || c["positive_separation_verified"] != true {
		t.Fatalf("unexpected continuous summary: %+v", c)
	}
	if d["schur_orthogonality_verified"] != true || d["sylvester_residual_verified"] != true ||
		d["kronecker_cross_check_verified"] != true || d["positive_separation_verified"] != true {
		t.Fatalf("unexpected discrete summary: %+v", d)
	}
}
