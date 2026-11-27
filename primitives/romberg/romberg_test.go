package romberg

import "testing"

func TestSolveRombergTariffPresets(t *testing.T) {
	okRep, err := SolveRombergTariff(PresetRombergSpec("certified_romberg_richardson_tableau_optimal", "prod-romberg"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_ROMBERG_RICHARDSON_TABLEAU_OPTIMAL" || !okRep.GateRombergSafe || !okRep.AnalyticExactAgreementOK || !okRep.RichardsonGainVerified || !okRep.TableauConvergedOK {
		t.Fatalf("expected CERTIFIED_ROMBERG_RICHARDSON_TABLEAU_OPTIMAL, got %+v", okRep)
	}

	warnRep, err := SolveRombergTariff(PresetRombergSpec("oscillatory_burst_higher_romberg_order_warn", "warn-romberg"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_ROMBERG_OSCILLATORY_REFINEMENT_NEAR_CAP" || !warnRep.GateRombergSafe || !warnRep.AnalyticExactAgreementOK {
		t.Fatalf("expected WARN_ROMBERG_OSCILLATORY_REFINEMENT_NEAR_CAP, got %+v", warnRep)
	}

	brkRep, err := SolveRombergTariff(PresetRombergSpec("sustained_demand_surge_budget_cap_breach", "breach-romberg"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_ROMBERG_BUDGET_OR_TOLERANCE_BREACH" || brkRep.GateRombergSafe {
		t.Fatalf("expected VIOLATED_ROMBERG_BUDGET_OR_TOLERANCE_BREACH, got %+v", brkRep)
	}
}
