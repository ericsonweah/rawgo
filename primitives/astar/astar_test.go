package astar

import "testing"

func TestAStarPresetsAndConsistencyInvariants(t *testing.T) {
	okRep, err := PlanAStarFailover(PresetAStarSpec("certified_astar_admissible_consistent", "test-astar-ok"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_ASTAR_ADMISSIBLE_OPTIMAL" || !okRep.GateOptimal || !okRep.AdmissibilityVerified || !okRep.ConsistencyVerified || !okRep.ZeroReopeningsVerified || okRep.FrontierPruningPct <= 0 {
		t.Fatalf("unexpected certified report: %+v", okRep)
	}

	warnRep, err := PlanAStarFailover(PresetAStarSpec("degraded_shortcut_frontier_graze_warn", "test-astar-warn"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_ASTAR_FRONTIER_NEAR_BUDGET" || !warnRep.GateOptimal || !warnRep.ConsistencyVerified {
		t.Fatalf("unexpected warn report: %+v", warnRep)
	}

	brkRep, err := PlanAStarFailover(PresetAStarSpec("inconsistent_overestimated_heuristic_breach", "test-astar-brk"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_INCONSISTENT_HEURISTIC_OR_SLA" || brkRep.GateOptimal || brkRep.AdmissibilityVerified {
		t.Fatalf("unexpected breach report: %+v", brkRep)
	}
}
