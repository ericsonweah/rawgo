package submodular

import (
	"encoding/json"
	"testing"
)

func TestOptimizeSubmodularPlacementPresets(t *testing.T) {
	cert, err := OptimizeSubmodularPlacement(PresetSubmodularSpec("certified_lazy_greedy_high_coverage", "submod-cert"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if cert.Verdict != VerdictCertifiedSubmodularCovered || !cert.GateHealthy || !cert.SubmodularityVerified || !cert.NemhauserBoundSatisfied {
		t.Fatalf("expected %s healthy, got %s (cov=%.2f diag=%s)",
			VerdictCertifiedSubmodularCovered, cert.Verdict, cert.AchievedCoveragePct, cert.Diagnostic)
	}
	if cert.LazyEvaluationsSkipped == 0 {
		t.Fatalf("expected Minoux lazy-greedy skips > 0, got 0")
	}
	if _, jErr := json.Marshal(cert); jErr != nil {
		t.Fatalf("json.Marshal(cert): %v", jErr)
	}

	tight, err := OptimizeSubmodularPlacement(PresetSubmodularSpec("tight_probe_budget_diminishing_returns", "submod-tight"))
	if err != nil {
		t.Fatalf("tight preset failed: %v", err)
	}
	if tight.Verdict != VerdictWarnBudgetDiminishing || !tight.GateHealthy || !tight.NemhauserBoundSatisfied {
		t.Fatalf("expected %s warn-healthy, got %s (cov=%.2f diag=%s)",
			VerdictWarnBudgetDiminishing, tight.Verdict, tight.AchievedCoveragePct, tight.Diagnostic)
	}
	if _, jErr := json.Marshal(tight); jErr != nil {
		t.Fatalf("json.Marshal(tight): %v", jErr)
	}

	blind, err := OptimizeSubmodularPlacement(PresetSubmodularSpec("starved_budget_critical_blind_spots", "submod-blind"))
	if err != nil {
		t.Fatalf("blind preset failed: %v", err)
	}
	if blind.Verdict != VerdictInsufficientBlindSpots || blind.GateHealthy || len(blind.UncoveredCriticalModes) < 2 {
		t.Fatalf("expected %s rejected with blind spots, got %s (cov=%.2f diag=%s)",
			VerdictInsufficientBlindSpots, blind.Verdict, blind.AchievedCoveragePct, blind.Diagnostic)
	}
	if _, jErr := json.Marshal(blind); jErr != nil {
		t.Fatalf("json.Marshal(blind): %v", jErr)
	}
}
