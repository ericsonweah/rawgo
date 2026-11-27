package aitken

import "testing"

func TestSolveAitkenTariffPresets(t *testing.T) {
	okRep, err := SolveAitkenTariff(PresetAitkenSpec("certified_aitken_wynn_epsilon_optimal", "prod-aitken"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_AITKEN_WYNN_EPSILON_OPTIMAL" || !okRep.GateAitkenSafe || !okRep.WynnCol2MatchesAitkenOK || !okRep.ExtrapolationGainVerified || !okRep.FixedPointConvergedOK {
		t.Fatalf("expected CERTIFIED_AITKEN_WYNN_EPSILON_OPTIMAL, got %+v", okRep)
	}

	warnRep, err := SolveAitkenTariff(PresetAitkenSpec("slow_contraction_near_spectral_radius_one_warn", "warn-aitken"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_AITKEN_SLOW_CONTRACTION_NEAR_CAP" || !warnRep.GateAitkenSafe || !warnRep.FixedPointConvergedOK {
		t.Fatalf("expected WARN_AITKEN_SLOW_CONTRACTION_NEAR_CAP, got %+v", warnRep)
	}

	brkRep, err := SolveAitkenTariff(PresetAitkenSpec("divergent_or_surge_fixed_point_cap_breach", "breach-aitken"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_AITKEN_STAGNATION_OR_BUDGET_BREACH" || brkRep.GateAitkenSafe {
		t.Fatalf("expected VIOLATED_AITKEN_STAGNATION_OR_BUDGET_BREACH, got %+v", brkRep)
	}
}
