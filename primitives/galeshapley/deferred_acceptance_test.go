package galeshapley

import (
	"encoding/json"
	"testing"
)

func TestSolveCapacitatedStableMatchingPresets(t *testing.T) {
	cert, err := SolveCapacitatedStableMatching(PresetStableMatchingSpec("certified_workload_optimal_stable_placement", "gs-cert"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if cert.Verdict != VerdictCertifiedStableMatching || !cert.GateStable || !cert.PairwiseStableVerified || !cert.StrategyProofVerified {
		t.Fatalf("expected %s stable, got %s (diag=%s)", VerdictCertifiedStableMatching, cert.Verdict, cert.Diagnostic)
	}
	if cert.MatchedWorkloadsCount != 6 || cert.BlockingPairsCount != 0 || cert.StrategicManipulations != 0 {
		t.Fatalf("expected 6/6 matched, 0 blocking pairs, 0 manipulations, got matched=%d blk=%d manip=%d",
			cert.MatchedWorkloadsCount, cert.BlockingPairsCount, cert.StrategicManipulations)
	}
	if _, jErr := json.Marshal(cert); jErr != nil {
		t.Fatalf("json.Marshal(cert): %v", jErr)
	}

	overRep, err := SolveCapacitatedStableMatching(PresetStableMatchingSpec("over_subscribed_capacity_stable_truncation", "gs-over"))
	if err != nil {
		t.Fatalf("oversubscribed preset failed: %v", err)
	}
	if overRep.Verdict != VerdictWarnUnassignedOverDemand || !overRep.GateStable || !overRep.PairwiseStableVerified {
		t.Fatalf("expected %s warn-stable, got %s (diag=%s)", VerdictWarnUnassignedOverDemand, overRep.Verdict, overRep.Diagnostic)
	}
	if overRep.MatchedWorkloadsCount != 5 || overRep.UnassignedWorkloadsCount != 1 || overRep.BlockingPairsCount != 0 {
		t.Fatalf("expected 5 matched, 1 unassigned, 0 blocking pairs, got m=%d u=%d blk=%d",
			overRep.MatchedWorkloadsCount, overRep.UnassignedWorkloadsCount, overRep.BlockingPairsCount)
	}
	if _, jErr := json.Marshal(overRep); jErr != nil {
		t.Fatalf("json.Marshal(overRep): %v", jErr)
	}

	blk, err := SolveCapacitatedStableMatching(PresetStableMatchingSpec("greedy_fifo_blocking_pair_instability", "gs-blk"))
	if err != nil {
		t.Fatalf("blocking-pair preset failed: %v", err)
	}
	if blk.Verdict != VerdictBlockedInstabilityPair || blk.GateStable || blk.PairwiseStableVerified || blk.BlockingPairsCount < 2 {
		t.Fatalf("expected %s blocked with >=2 blocking pairs, got %s blk=%d (diag=%s)",
			VerdictBlockedInstabilityPair, blk.Verdict, blk.BlockingPairsCount, blk.Diagnostic)
	}
	if _, jErr := json.Marshal(blk); jErr != nil {
		t.Fatalf("json.Marshal(blk): %v", jErr)
	}
}
