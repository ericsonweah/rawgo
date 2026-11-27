package cbf

import "testing"

func TestEvaluateHostCBFSafetyFilter(t *testing.T) {
	nomRep, err := EvaluateHostCBFSafetyFilter(HostCBFSafetySpec{
		FilterName: "interior-safe",
		Preset:     "nominal_interior_pass_through",
	})
	if err != nil {
		t.Fatalf("nominal_interior_pass_through failed: %v", err)
	}
	if nomRep.Verdict != "SAFE_NOMINAL_UNMODIFIED" || !nomRep.KKTOptimalVerified || nomRep.InterventionL2Norm > 1e-4 {
		t.Fatalf("expected SAFE_NOMINAL_UNMODIFIED with zero intervention, got %+v", nomRep)
	}

	clampRep, err := EvaluateHostCBFSafetyFilter(HostCBFSafetySpec{
		FilterName: "oom-boundary-clamp",
		Preset:     "boundary_oom_minimally_invasive_clamp",
	})
	if err != nil {
		t.Fatalf("boundary_oom_minimally_invasive_clamp failed: %v", err)
	}
	if clampRep.Verdict != "SAFE_CBF_CLAMPED_INVARIANT" || !clampRep.KKTOptimalVerified || !clampRep.ForwardInvariantSafe || clampRep.InterventionL2Norm <= 0.1 {
		t.Fatalf("expected KKT-verified SAFE_CBF_CLAMPED_INVARIANT, got %+v", clampRep)
	}
	if clampRep.Barriers[0].NominalRateLHS >= 0 || clampRep.Barriers[0].FilteredRateLHS < -1e-4 {
		t.Fatalf("expected nominal OOM rate < 0 rescued to >= 0 by CBF-QP, got %+v", clampRep.Barriers[0])
	}

	infeasRep, err := EvaluateHostCBFSafetyFilter(HostCBFSafetySpec{
		FilterName: "conflicting-bounds-shed",
		Preset:     "infeasible_conflicting_actuation_bounds",
	})
	if err != nil {
		t.Fatalf("infeasible_conflicting_actuation_bounds failed: %v", err)
	}
	if infeasRep.Verdict != "INFEASIBLE_EMERGENCY_SHED" || infeasRep.QPFeasible || infeasRep.GateAllowed {
		t.Fatalf("expected INFEASIBLE_EMERGENCY_SHED, got %+v", infeasRep)
	}
}
