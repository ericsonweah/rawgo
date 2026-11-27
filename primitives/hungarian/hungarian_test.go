package hungarian

import (
	"encoding/json"
	"testing"
)

func TestHungarianAssignmentAllRegimes(t *testing.T) {
	repCert, err := SolveHungarianAssignment(PresetHungarianSpec("certified_hungarian_nvlink_zero_gap", "test-hng-cert"))
	if err != nil {
		t.Fatalf("certified SolveHungarianAssignment failed: %v", err)
	}
	if repCert.Verdict != "CERTIFIED_HUNGARIAN_PRIMAL_DUAL_OPTIMAL" || !repCert.GateSafe {
		t.Fatalf("expected CERTIFIED_HUNGARIAN_PRIMAL_DUAL_OPTIMAL, got %s (%s)", repCert.Verdict, repCert.Diagnostic)
	}
	if !repCert.DualFeasibleVerified || !repCert.StrongDualityZeroGapVerified || repCert.GreedySavingsPct <= 10.0 {
		t.Fatalf("expected dual feasibility, zero gap, and greedy savings: %+v", repCert)
	}

	repWarn, err := SolveHungarianAssignment(PresetHungarianSpec("tight_failover_sensitivity_near_cap_warn", "test-hng-warn"))
	if err != nil {
		t.Fatalf("warn SolveHungarianAssignment failed: %v", err)
	}
	if repWarn.Verdict != "WARN_HUNGARIAN_ASSIGNMENT_NEAR_BUDGET" || !repWarn.GateSafe {
		t.Fatalf("expected WARN_HUNGARIAN_ASSIGNMENT_NEAR_BUDGET, got %s (%s)", repWarn.Verdict, repWarn.Diagnostic)
	}

	repBad, err := SolveHungarianAssignment(PresetHungarianSpec("degraded_socket_cost_budget_breach", "test-hng-bad"))
	if err != nil {
		t.Fatalf("breach SolveHungarianAssignment failed: %v", err)
	}
	if repBad.Verdict != "VIOLATED_HUNGARIAN_BUDGET_INFEASIBLE" || repBad.GateSafe {
		t.Fatalf("expected VIOLATED_HUNGARIAN_BUDGET_INFEASIBLE & !GateSafe, got %s (%s)", repBad.Verdict, repBad.Diagnostic)
	}

	for _, rep := range []*HungarianReport{repCert, repWarn, repBad} {
		if _, jErr := json.Marshal(rep); jErr != nil {
			t.Fatalf("json.Marshal failed for %s: %v", rep.Preset, jErr)
		}
	}
}
