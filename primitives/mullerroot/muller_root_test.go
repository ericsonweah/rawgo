package mullerroot

import (
	"math"
	"testing"
)

func TestSolveMullerRootTariffPresets(t *testing.T) {
	okSpec := PresetMullerRootSpec("certified_muller_parabolic_superlinear_optimal", "test-mlr-ok")
	okRep, err := SolveMullerRootTariff(okSpec)
	if err != nil {
		t.Fatalf("SolveMullerRootTariff optimal failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_MULLER_PARABOLIC_SUPERLINEAR_OPTIMAL" || !okRep.GateMullerSafe {
		t.Fatalf("expected CERTIFIED_MULLER_PARABOLIC_SUPERLINEAR_OPTIMAL, got %+v", okRep)
	}
	if !okRep.SuperlinearGainVerified || !okRep.BisectionAgreementOK || math.Abs(okRep.TotalEquilibriumSpendUSD-470.0) > 1e-5 {
		t.Fatalf("unexpected Muller equilibrium ($470.00/hr): %+v", okRep)
	}

	warnSpec := PresetMullerRootSpec("steep_hyperbolic_curvature_near_cap_warn", "test-mlr-warn")
	warnRep, err := SolveMullerRootTariff(warnSpec)
	if err != nil {
		t.Fatalf("SolveMullerRootTariff warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_STEEP_CURVATURE_OR_BUDGET_NEAR_CAP" || !warnRep.GateMullerSafe || math.Abs(warnRep.TotalEquilibriumSpendUSD-520.0) > 1e-5 {
		t.Fatalf("expected WARN_STEEP_CURVATURE_OR_BUDGET_NEAR_CAP ($520.00/hr), got %+v", warnRep)
	}

	brkSpec := PresetMullerRootSpec("unbracketed_drift_or_budget_cap_breach", "test-mlr-breach")
	brkRep, err := SolveMullerRootTariff(brkSpec)
	if err != nil {
		t.Fatalf("SolveMullerRootTariff breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_MULLER_BRACKET_OR_BUDGET_BREACH" || brkRep.GateMullerSafe {
		t.Fatalf("expected VIOLATED_MULLER_BRACKET_OR_BUDGET_BREACH, got %+v", brkRep)
	}
}
