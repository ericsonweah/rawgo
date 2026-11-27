package steffensen

import "testing"

func TestSolveSteffensenTariffPresets(t *testing.T) {
	okRep, err := SolveSteffensenTariff(PresetSteffensenSpec("certified_steffensen_aitken_quadratic_optimal", "prod-steff"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_STEFFENSEN_AITKEN_QUADRATIC_OPTIMAL" || !okRep.GateSteffensenSafe || !okRep.QuadraticGainVerified || !okRep.ResidualConvergedOK {
		t.Fatalf("expected CERTIFIED_STEFFENSEN_AITKEN_QUADRATIC_OPTIMAL, got %+v", okRep)
	}

	warnRep, err := SolveSteffensenTariff(PresetSteffensenSpec("steep_overshoot_safeguard_near_cap_warn", "warn-steff"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_STEFFENSEN_SAFEGUARD_DAMPING_NEAR_CAP" || !warnRep.GateSteffensenSafe || warnRep.TotalSafeguardFallbacks < 1 {
		t.Fatalf("expected WARN_STEFFENSEN_SAFEGUARD_DAMPING_NEAR_CAP with safeguard steps, got %+v", warnRep)
	}

	brkRep, err := SolveSteffensenTariff(PresetSteffensenSpec("unbracketed_or_surge_tariff_cap_breach", "breach-steff"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_STEFFENSEN_BRACKET_OR_BUDGET_BREACH" || brkRep.GateSteffensenSafe {
		t.Fatalf("expected VIOLATED_STEFFENSEN_BRACKET_OR_BUDGET_BREACH, got %+v", brkRep)
	}
}
