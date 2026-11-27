package gausskronrod

import "testing"

func TestSolveGaussKronrodPresets(t *testing.T) {
	okRep, err := SolveGaussKronrod(PresetGaussKronrodSpec("certified_gauss_kronrod_g7k15_optimal", "prod-gk"))
	if err != nil {
		t.Fatalf("clean preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_GAUSS_KRONROD_G7K15_OPTIMAL" || !okRep.GateGaussKronrodSafe || !okRep.PolynomialDegreeExactOK || !okRep.AnalyticExactAgreementOK || !okRep.NestedAbscissaReuseOK {
		t.Fatalf("expected CERTIFIED_GAUSS_KRONROD_G7K15_OPTIMAL, got %+v", okRep)
	}

	warnRep, err := SolveGaussKronrod(PresetGaussKronrodSpec("sharp_gradient_burst_near_cap_warn", "warn-gk"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_GAUSS_KRONROD_SHARP_GRADIENT_NEAR_CAP" || !warnRep.GateGaussKronrodSafe || !warnRep.AnalyticExactAgreementOK {
		t.Fatalf("expected WARN_GAUSS_KRONROD_SHARP_GRADIENT_NEAR_CAP, got %+v", warnRep)
	}

	brkRep, err := SolveGaussKronrod(PresetGaussKronrodSpec("sustained_spike_budget_cap_breach", "breach-gk"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_GAUSS_KRONROD_BUDGET_BREACH" || brkRep.GateGaussKronrodSafe {
		t.Fatalf("expected VIOLATED_GAUSS_KRONROD_BUDGET_BREACH, got %+v", brkRep)
	}
}
