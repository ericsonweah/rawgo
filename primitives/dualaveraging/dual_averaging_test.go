package dualaveraging

import (
	"testing"
)

func TestOptimizeDualAveragingPresetsAndNesterovBound(t *testing.T) {
	optRep, err := OptimizeDualAveraging(PresetDualAveragingSpec("certified_dual_averaging_ergodic_optimal", "rda-opt"))
	if err != nil {
		t.Fatalf("OptimizeDualAveraging optimal failed: %v", err)
	}
	if optRep.Verdict != "CERTIFIED_DUAL_AVERAGING_ERGODIC_OPTIMAL" || !optRep.GateSolvent {
		t.Fatalf("expected CERTIFIED_DUAL_AVERAGING_ERGODIC_OPTIMAL, got %+v", optRep)
	}
	if !optRep.SimplexFeasibleVerified || !optRep.PrimalDualBracketVerified || optRep.SavingsVsUniformPct <= 15.0 {
		t.Fatalf("expected simplex feasibility, Nesterov lower bracket, and >15%% savings, got %+v", optRep)
	}
	if optRep.ErgodicDualityGapUSD > 5.0 {
		t.Fatalf("expected tight ergodic duality gap <= $5/hr, got %.4f", optRep.ErgodicDualityGapUSD)
	}

	warnRep, err := OptimizeDualAveraging(PresetDualAveragingSpec("tight_egress_hinge_kink_near_cap_warn", "rda-warn"))
	if err != nil {
		t.Fatalf("OptimizeDualAveraging warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_DUAL_AVERAGING_HINGE_NEAR_CAP" || !warnRep.GateSolvent {
		t.Fatalf("expected WARN_DUAL_AVERAGING_HINGE_NEAR_CAP, got %+v", warnRep)
	}

	brkRep, err := OptimizeDualAveraging(PresetDualAveragingSpec("severe_egress_tariff_shock_budget_breach", "rda-breach"))
	if err != nil {
		t.Fatalf("OptimizeDualAveraging breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_DUAL_AVERAGING_BUDGET_BREACH" || brkRep.GateSolvent {
		t.Fatalf("expected VIOLATED_DUAL_AVERAGING_BUDGET_BREACH, got %+v", brkRep)
	}
	if brkRep.NesterovDualLowerUSD <= brkRep.BudgetCapUSD {
		t.Fatalf("expected Nesterov lower bound d*=%.2f > $%.0f budget impossibility certificate",
			brkRep.NesterovDualLowerUSD, brkRep.BudgetCapUSD)
	}
}
