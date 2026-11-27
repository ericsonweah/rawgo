package goldensection

import (
	"math"
	"testing"
)

func TestSolveGoldenSectionTariffPresets(t *testing.T) {
	okSpec := PresetGoldenSectionSpec("certified_golden_fibonacci_unimodal_optimal", "test-gds-ok")
	okRep, err := SolveGoldenSectionTariff(okSpec)
	if err != nil {
		t.Fatalf("SolveGoldenSectionTariff optimal failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_GOLDEN_FIBONACCI_MINIMAX_OPTIMAL" || !okRep.GateGoldenSectionSafe {
		t.Fatalf("expected CERTIFIED_GOLDEN_FIBONACCI_MINIMAX_OPTIMAL, got %+v", okRep)
	}
	if !okRep.ExactTauShrinkVerified || !okRep.FibonacciCrossCheckOK || okRep.TotalReusedEvaluations != okRep.TotalGoldenSteps {
		t.Fatalf("unexpected golden-section reuse/Fibonacci invariants: %+v", okRep)
	}

	warnSpec := PresetGoldenSectionSpec("sharp_kink_tight_budget_ceiling_warn", "test-gds-warn")
	warnRep, err := SolveGoldenSectionTariff(warnSpec)
	if err != nil {
		t.Fatalf("SolveGoldenSectionTariff warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_SHARP_KINK_OR_BUDGET_NEAR_CEILING" || !warnRep.GateGoldenSectionSafe || math.Abs(warnRep.TotalOptimalSpendUSD-504.0) > 1e-4 {
		t.Fatalf("expected WARN_SHARP_KINK_OR_BUDGET_NEAR_CEILING ($504.00/hr), got %+v", warnRep)
	}

	brkSpec := PresetGoldenSectionSpec("surge_floor_tariff_cap_breach", "test-gds-breach")
	brkRep, err := SolveGoldenSectionTariff(brkSpec)
	if err != nil {
		t.Fatalf("SolveGoldenSectionTariff breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_GOLDEN_BUDGET_OR_UNIMODALITY_BREACH" || brkRep.GateGoldenSectionSafe {
		t.Fatalf("expected VIOLATED_GOLDEN_BUDGET_OR_UNIMODALITY_BREACH, got %+v", brkRep)
	}
}
