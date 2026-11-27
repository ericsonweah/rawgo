package bellmanford

import (
	"testing"
)

func TestDetectBellmanFordNegativeCyclePresets(t *testing.T) {
	optRep, err := DetectBellmanFordNegativeCycle(PresetBellmanFordSpec("certified_bellmanford_potential_consistent", "mesh-opt"))
	if err != nil {
		t.Fatalf("DetectBellmanFordNegativeCycle optimal failed: %v", err)
	}
	if optRep.Verdict != "CERTIFIED_BELLMAN_FORD_POTENTIAL_CONSISTENT" || !optRep.GateConsistent {
		t.Fatalf("expected CERTIFIED_BELLMAN_FORD_POTENTIAL_CONSISTENT, got %+v", optRep)
	}
	if !optRep.NegativeCycleFreeVerified || !optRep.DualPotentialFeasibleVerified || optRep.KarpMinMeanCycleMS <= 1.5 {
		t.Fatalf("expected feasible potentials and positive Karp mean cycle, got %+v", optRep)
	}

	warnRep, err := DetectBellmanFordNegativeCycle(PresetBellmanFordSpec("near_zero_cycle_arbitrage_drift_warn", "mesh-warn"))
	if err != nil {
		t.Fatalf("DetectBellmanFordNegativeCycle warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_CYCLE_SLACK_NEAR_ARBITRAGE" || !warnRep.GateConsistent {
		t.Fatalf("expected WARN_CYCLE_SLACK_NEAR_ARBITRAGE, got %+v", warnRep)
	}

	brkRep, err := DetectBellmanFordNegativeCycle(PresetBellmanFordSpec("negative_bgp_oscillation_cycle_breach", "mesh-breach"))
	if err != nil {
		t.Fatalf("DetectBellmanFordNegativeCycle breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_NEGATIVE_CYCLE_WITNESS_FOUND" || brkRep.GateConsistent || brkRep.NegativeCycleSumMS >= 0 || len(brkRep.NegativeCycleWitness) < 3 {
		t.Fatalf("expected negative-cycle witness with sum < 0, got %+v", brkRep)
	}
}
