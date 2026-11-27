package shubertpiyavskii

import (
	"math"
	"testing"
)

func TestSolveShubertPiyavskiiPresets(t *testing.T) {
	okSpec := PresetShubertPiyavskiiSpec("certified_shubert_global_multimodal_optimal", "test-shp-ok")
	okRep, err := SolveShubertPiyavskii(okSpec)
	if err != nil {
		t.Fatalf("SolveShubertPiyavskii optimal failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_SHUBERT_PIYAVSKII_GLOBAL_OPTIMAL" || !okRep.GateShubertSafe {
		t.Fatalf("expected CERTIFIED_SHUBERT_PIYAVSKII_GLOBAL_OPTIMAL, got %+v", okRep)
	}
	if !okRep.LipschitzBoundValidOK || !okRep.NonConvexTrapEscapedOK || math.Abs(okRep.TotalBestUpperSpendUSD-458.0) > 0.25 {
		t.Fatalf("unexpected Shubert-Piyavskii global optimum ($458.00/hr): %+v", okRep)
	}

	warnSpec := PresetShubertPiyavskiiSpec("high_lipschitz_oscillation_tight_cap_warn", "test-shp-warn")
	warnRep, err := SolveShubertPiyavskii(warnSpec)
	if err != nil {
		t.Fatalf("SolveShubertPiyavskii warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_HIGH_LIPSCHITZ_TEETH_OR_CAP_TIGHT" || !warnRep.GateShubertSafe || math.Abs(warnRep.TotalBestUpperSpendUSD-512.0) > 0.25 {
		t.Fatalf("expected WARN_HIGH_LIPSCHITZ_TEETH_OR_CAP_TIGHT ($512.00/hr), got %+v", warnRep)
	}

	brkSpec := PresetShubertPiyavskiiSpec("nonconvex_floor_budget_breach", "test-shp-breach")
	brkRep, err := SolveShubertPiyavskii(brkSpec)
	if err != nil {
		t.Fatalf("SolveShubertPiyavskii breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_SHUBERT_BUDGET_OR_LIPSCHITZ_BREACH" || brkRep.GateShubertSafe || brkRep.TotalSawtoothLowerBoundUSD <= brkRep.HourlyBudgetCapUSD {
		t.Fatalf("expected VIOLATED_SHUBERT_BUDGET_OR_LIPSCHITZ_BREACH with lower > cap, got %+v", brkRep)
	}
}
