package driftpenalty

import (
	"encoding/json"
	"testing"
)

func TestDriftPenaltyAllRegimes(t *testing.T) {
	repCert, err := EvaluateDriftPenalty(PresetDriftPenaltySpec("certified_slater_lyapunov_v_balanced", "test-dpp-cert"))
	if err != nil {
		t.Fatalf("certified EvaluateDriftPenalty failed: %v", err)
	}
	if repCert.Verdict != "CERTIFIED_DRIFT_PENALTY_QUEUE_STABLE" || !repCert.GateSafe {
		t.Fatalf("expected CERTIFIED_DRIFT_PENALTY_QUEUE_STABLE, got %s (diag=%s)", repCert.Verdict, repCert.Diagnostic)
	}
	if !repCert.MeanRateStabilityVerified || !repCert.VirtualBudgetsSatisfied || !repCert.BacklogBoundVerified || !repCert.PenaltyBoundVerified {
		t.Fatalf("expected all Lyapunov bounds verified: %+v", repCert)
	}

	repWarn, err := EvaluateDriftPenalty(PresetDriftPenaltySpec("high_v_aggressive_cost_backlog_graze", "test-dpp-warn"))
	if err != nil {
		t.Fatalf("warn EvaluateDriftPenalty failed: %v", err)
	}
	if repWarn.Verdict != "WARN_HIGH_V_BACKLOG_DELAY_TRADEOFF" || !repWarn.GateSafe {
		t.Fatalf("expected WARN_HIGH_V_BACKLOG_DELAY_TRADEOFF, got %s (diag=%s)", repWarn.Verdict, repWarn.Diagnostic)
	}
	// Higher V must yield lower or equal time-average penalty and larger queue backlog!
	if repWarn.TimeAvgTotalBacklog <= repCert.TimeAvgTotalBacklog {
		t.Fatalf("expected [O(1/V), O(V)] larger backlog at V=%.1f vs V=%.1f: %.2f <= %.2f",
			repWarn.TradeoffParamV, repCert.TradeoffParamV, repWarn.TimeAvgTotalBacklog, repCert.TimeAvgTotalBacklog)
	}

	repBad, err := EvaluateDriftPenalty(PresetDriftPenaltySpec("super_capacity_arrival_burst_unstable", "test-dpp-bad"))
	if err != nil {
		t.Fatalf("unstable EvaluateDriftPenalty failed: %v", err)
	}
	if repBad.Verdict != "VIOLATED_CAPACITY_REGION_UNSTABLE" || repBad.GateSafe {
		t.Fatalf("expected VIOLATED_CAPACITY_REGION_UNSTABLE & !GateSafe, got %s", repBad.Verdict)
	}
	if repBad.SlaterEpsilonMargin >= 0 {
		t.Fatalf("expected negative Slater margin outside capacity region, got %.4f", repBad.SlaterEpsilonMargin)
	}
	for _, rep := range []*DriftPenaltyReport{repCert, repWarn, repBad} {
		if _, jErr := json.Marshal(rep); jErr != nil {
			t.Fatalf("json.Marshal failed for %s: %v", rep.Preset, jErr)
		}
	}
}
