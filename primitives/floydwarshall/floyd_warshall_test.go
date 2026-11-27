package floydwarshall

import "testing"

func TestFloydWarshallPresetsAndMetricInvariants(t *testing.T) {
	okRep, err := ComputeFloydWarshallClosure(PresetFloydWarshallSpec("certified_floyd_warshall_all_pairs_metric", "test-fw-ok"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_FLOYD_WARSHALL_ALL_PAIRS_METRIC" || !okRep.GateMetric || !okRep.DiagonalNonNegativeVerified || !okRep.TriangleInequalityVerified || !okRep.AllPairsStronglyConnected {
		t.Fatalf("unexpected certified report: %+v", okRep)
	}

	warnRep, err := ComputeFloydWarshallClosure(PresetFloydWarshallSpec("elevated_transitive_diameter_graze_warn", "test-fw-warn"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_ALL_PAIRS_DIAMETER_NEAR_BUDGET" || !warnRep.GateMetric || !warnRep.DiagonalNonNegativeVerified {
		t.Fatalf("unexpected warn report: %+v", warnRep)
	}

	brkRep, err := ComputeFloydWarshallClosure(PresetFloydWarshallSpec("tropical_diagonal_negative_trace_breach", "test-fw-brk"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_TROPICAL_DIAGONAL_NEGATIVE_TRACE" || brkRep.GateMetric || brkRep.DiagonalNonNegativeVerified || len(brkRep.NegativeTraceWitness) < 2 {
		t.Fatalf("unexpected breach report: %+v", brkRep)
	}
}
