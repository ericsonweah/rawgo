package corecoalition

import (
	"math"
	"testing"
)

func TestSolveCoreAndNucleolusPresets(t *testing.T) {
	cert, err := SolveCoreAndNucleolus(PresetCooperativeCostSpec("certified_submodular_core_nucleolus", "pool-cert"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if cert.Verdict != VerdictCertifiedCoreNucleolus || !cert.GateStable {
		t.Fatalf("expected %s stable, got %s (diag=%s)", VerdictCertifiedCoreNucleolus, cert.Verdict, cert.Diagnostic)
	}
	if !cert.CoreNonEmpty || !cert.AllocationInCore || cert.BlockingCoalitionsCount != 0 || cert.LeastCoreEpsilonCents >= 0 {
		t.Fatalf("expected non-empty core with epsilon* < 0 and 0 blocking coalitions, got eps=%.2f blk=%d",
			cert.LeastCoreEpsilonCents, cert.BlockingCoalitionsCount)
	}

	emptyRep, err := SolveCoreAndNucleolus(PresetCooperativeCostSpec("empty_core_positive_least_core_epsilon", "pool-empty"))
	if err != nil {
		t.Fatalf("empty-core preset failed: %v", err)
	}
	if emptyRep.Verdict != VerdictWarnEmptyCoreLeastCore || !emptyRep.GateStable {
		t.Fatalf("expected %s warn-stable, got %s (eps=%.2f, diag=%s)",
			VerdictWarnEmptyCoreLeastCore, emptyRep.Verdict, emptyRep.LeastCoreEpsilonCents, emptyRep.Diagnostic)
	}
	// Exact analytical Least-Core epsilon* for symmetric 4-tenant game (c(3)=62000, c(4)=88000):
	// sum_i x_i = 88000 => symmetric x_i = 22000 => triple sum = 66000 => excess = 66000 - 62000 = +4000 cents!
	if math.Abs(emptyRep.LeastCoreEpsilonCents-4000.0) > 5.0 {
		t.Fatalf("expected exact Least-Core epsilon* ~= 4000.0 cents, got %.2f", emptyRep.LeastCoreEpsilonCents)
	}

	blk, err := SolveCoreAndNucleolus(PresetCooperativeCostSpec("blocking_subcoalition_defection_subsidy", "pool-blk"))
	if err != nil {
		t.Fatalf("defection preset failed: %v", err)
	}
	if blk.Verdict != VerdictBlockedDefectionSubsidy || blk.GateStable {
		t.Fatalf("expected %s blocked, got %s (diag=%s)", VerdictBlockedDefectionSubsidy, blk.Verdict, blk.Diagnostic)
	}
	if !blk.CoreNonEmpty || blk.AllocationInCore || blk.EvaluatedMaxExcessCents < 13999.0 {
		t.Fatalf("expected non-empty Core but blocking flat-tariff excess >= 14000 cents, got core=%v inCore=%v maxEx=%.2f",
			blk.CoreNonEmpty, blk.AllocationInCore, blk.EvaluatedMaxExcessCents)
	}
}
