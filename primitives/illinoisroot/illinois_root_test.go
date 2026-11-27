package illinoisroot

import "testing"

func TestSolveIllinoisRootTariffPresets(t *testing.T) {
	okRep, err := SolveIllinoisRootTariff(PresetIllinoisRootSpec("certified_illinois_half_retention_optimal", "prod-illinois"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_ILLINOIS_HALF_RETENTION_OPTIMAL" || !okRep.GateIllinoisSafe || !okRep.AntiStagnationGainOK || !okRep.BracketSignOppositeOK {
		t.Fatalf("expected CERTIFIED_ILLINOIS_HALF_RETENTION_OPTIMAL, got %+v", okRep)
	}

	warnRep, err := SolveIllinoisRootTariff(PresetIllinoisRootSpec("high_convexity_repeated_halving_near_cap_warn", "warn-illinois"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_ILLINOIS_HEAVY_CURVATURE_NEAR_CAP" || !warnRep.GateIllinoisSafe || !warnRep.AntiStagnationGainOK {
		t.Fatalf("expected WARN_ILLINOIS_HEAVY_CURVATURE_NEAR_CAP, got %+v", warnRep)
	}

	brkRep, err := SolveIllinoisRootTariff(PresetIllinoisRootSpec("illinois_unbracketed_or_surge_cap_breach", "breach-illinois"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_ILLINOIS_BRACKET_OR_BUDGET_BREACH" || brkRep.GateIllinoisSafe {
		t.Fatalf("expected VIOLATED_ILLINOIS_BRACKET_OR_BUDGET_BREACH, got %+v", brkRep)
	}
}
