package branchbound

import (
	"encoding/json"
	"testing"
)

func TestBranchBoundMILPAllRegimes(t *testing.T) {
	repCert, err := SolveBranchBoundMILP(PresetBranchBoundSpec("certified_zero_gap_anti_affinity_milp", "test-bnb-cert"))
	if err != nil {
		t.Fatalf("certified SolveBranchBoundMILP failed: %v", err)
	}
	if repCert.Verdict != "CERTIFIED_BRANCH_BOUND_ZERO_GAP_OPTIMAL" || !repCert.GateSafe {
		t.Fatalf("expected CERTIFIED_BRANCH_BOUND_ZERO_GAP_OPTIMAL, got %s (%s)", repCert.Verdict, repCert.Diagnostic)
	}
	if !repCert.FeasibleIntegerFound || !repCert.ZeroOptimalityGapVerified || !repCert.AntiAffinityVerified || repCert.CoverCutsAdded < 1 {
		t.Fatalf("expected zero-gap feasible integer proof with cover cuts: %+v", repCert)
	}

	repWarn, err := SolveBranchBoundMILP(PresetBranchBoundSpec("fractional_symmetry_deep_tree_warn", "test-bnb-warn"))
	if err != nil {
		t.Fatalf("warn SolveBranchBoundMILP failed: %v", err)
	}
	if repWarn.Verdict != "WARN_SYMMETRY_INTEGRALITY_GAP_NEAR_BUDGET" || !repWarn.GateSafe {
		t.Fatalf("expected WARN_SYMMETRY_INTEGRALITY_GAP_NEAR_BUDGET, got %s (%s)", repWarn.Verdict, repWarn.Diagnostic)
	}

	repBad, err := SolveBranchBoundMILP(PresetBranchBoundSpec("infeasible_anti_affinity_pigeonhole_breach", "test-bnb-bad"))
	if err != nil {
		t.Fatalf("breach SolveBranchBoundMILP failed: %v", err)
	}
	if repBad.Verdict != "INFEASIBLE_MILP_PLACEMENT_CONFLICT" || repBad.GateSafe || repBad.FeasibleIntegerFound {
		t.Fatalf("expected INFEASIBLE_MILP_PLACEMENT_CONFLICT & !FeasibleIntegerFound, got %+v", repBad)
	}

	for _, rep := range []*BranchBoundReport{repCert, repWarn, repBad} {
		if _, jErr := json.Marshal(rep); jErr != nil {
			t.Fatalf("json.Marshal failed for %s: %v", rep.Preset, jErr)
		}
	}
}
