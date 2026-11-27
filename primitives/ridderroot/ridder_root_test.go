package ridderroot

import "testing"

func TestSolveRidderRootTariffPresets(t *testing.T) {
	cert, err := SolveRidderRootTariff(PresetRidderRootSpec("certified_ridders_exponential_bracket_optimal", "prod-ridders"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if cert.Verdict != "CERTIFIED_RIDDERS_EXPONENTIAL_BRACKET_OPTIMAL" || !cert.GateRiddersSafe {
		t.Fatalf("unexpected certified verdict: %+v", cert)
	}
	if !cert.HardSignBracketVerified || !cert.ExponentialGainVerified || cert.SavedEvalsVsRegulaFalsi <= 0 {
		t.Fatalf("expected Ridders exponential factor to beat Regula Falsi: %+v", cert)
	}

	warnRep, err := SolveRidderRootTariff(PresetRidderRootSpec("asymmetric_curvature_near_budget_cap_warn", "warn-ridders"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_ASYMMETRIC_CURVATURE_NEAR_BUDGET_CAP" || !warnRep.GateRiddersSafe {
		t.Fatalf("unexpected warn verdict: %+v", warnRep)
	}
	if warnRep.SpendUtilizationPct < 85.0 || warnRep.SpendUtilizationPct > 100.0 {
		t.Fatalf("expected warn spend utilization in [85, 100], got %.2f", warnRep.SpendUtilizationPct)
	}

	breach, err := SolveRidderRootTariff(PresetRidderRootSpec("unbracketed_or_surge_budget_cap_breach", "breach-ridders"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if breach.Verdict != "VIOLATED_RIDDERS_BRACKET_OR_BUDGET_BREACH" || breach.GateRiddersSafe {
		t.Fatalf("unexpected breach verdict: %+v", breach)
	}
}
