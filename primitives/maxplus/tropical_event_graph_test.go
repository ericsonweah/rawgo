package maxplus

import "testing"

func TestAnalyzeTropicalEventGraphPresets(t *testing.T) {
	cSpec := PresetMaxPlusSpec("certified_sub_sla_tropical_pipeline", "prod-release-teg")
	cRep, err := AnalyzeTropicalEventGraph(cSpec)
	if err != nil {
		t.Fatalf("certified maxplus failed: %v", err)
	}
	if !cRep.GateSafe || cRep.Verdict != VerdictCertifiedTropicalBounded {
		t.Fatalf("expected %s, got %s (%s)", VerdictCertifiedTropicalBounded, cRep.Verdict, cRep.Diagnostic)
	}
	if !cRep.KarpExactAgreement || !cRep.KleeneStarConverged || !cRep.EigenEquationVerified {
		t.Fatalf("expected Karp=Enum, KleeneStar, and Eigenvector equation to hold: %+v", cRep)
	}

	wSpec := PresetMaxPlusSpec("tight_critical_circuit_bottleneck_warn", "graze-release-teg")
	wRep, err := AnalyzeTropicalEventGraph(wSpec)
	if err != nil {
		t.Fatalf("warn maxplus failed: %v", err)
	}
	if !wRep.GateSafe || wRep.Verdict != VerdictWarnCriticalCircuitGraze {
		t.Fatalf("expected %s, got %s (util=%.2f%%, lambda=%.2fms)", VerdictWarnCriticalCircuitGraze, wRep.Verdict, wRep.BudgetUtilizationPct, wRep.KarpCycleMeanMS)
	}

	bSpec := PresetMaxPlusSpec("violated_positive_feedback_cycle_breach", "breach-release-teg")
	bRep, err := AnalyzeTropicalEventGraph(bSpec)
	if err != nil {
		t.Fatalf("breach maxplus failed: %v", err)
	}
	if bRep.GateSafe || bRep.Verdict != VerdictViolatedTropicalSLABreach {
		t.Fatalf("expected %s, got %s (lambda=%.2fms)", VerdictViolatedTropicalSLABreach, bRep.Verdict, bRep.KarpCycleMeanMS)
	}
}
