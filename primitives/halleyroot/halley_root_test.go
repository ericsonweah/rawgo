package halleyroot

import (
	"math"
	"testing"
)

func TestSolveHalleyRootTariffPresets(t *testing.T) {
	okSpec := PresetHalleyRootSpec("certified_halley_cubic_rational_optimal", "test-hly-ok")
	okRep, err := SolveHalleyRootTariff(okSpec)
	if err != nil {
		t.Fatalf("SolveHalleyRootTariff optimal failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_HALLEY_CUBIC_RATIONAL_OPTIMAL" || !okRep.GateHalleySafe {
		t.Fatalf("expected CERTIFIED_HALLEY_CUBIC_RATIONAL_OPTIMAL, got %+v", okRep)
	}
	if !okRep.StrictConvexityVerified || !okRep.CubicAdvantageVerified || okRep.SavedStepsVsNewton < 1 || math.Abs(okRep.TotalEquilibriumSpendUSD-462.0) > 1e-6 {
		t.Fatalf("unexpected Halley cubic invariants ($462.00/hr & fewer steps than Newton): %+v", okRep)
	}

	warnSpec := PresetHalleyRootSpec("high_jerk_third_deriv_ceiling_warn", "test-hly-warn")
	warnRep, err := SolveHalleyRootTariff(warnSpec)
	if err != nil {
		t.Fatalf("SolveHalleyRootTariff warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_HIGH_THIRD_DERIV_JERK_NEAR_BUDGET_CAP" || !warnRep.GateHalleySafe || math.Abs(warnRep.TotalEquilibriumSpendUSD-528.0) > 1e-6 {
		t.Fatalf("expected WARN_HIGH_THIRD_DERIV_JERK_NEAR_BUDGET_CAP ($528.00/hr), got %+v", warnRep)
	}

	brkSpec := PresetHalleyRootSpec("surge_cliff_or_denominator_stall_breach", "test-hly-breach")
	brkRep, err := SolveHalleyRootTariff(brkSpec)
	if err != nil {
		t.Fatalf("SolveHalleyRootTariff breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_HALLEY_BUDGET_OR_CURVATURE_BREACH" || brkRep.GateHalleySafe {
		t.Fatalf("expected VIOLATED_HALLEY_BUDGET_OR_CURVATURE_BREACH, got %+v", brkRep)
	}
}
