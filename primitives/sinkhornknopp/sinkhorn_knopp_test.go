package sinkhornknopp

import "testing"

func TestSinkhornKnoppPresetsAndBregmanInvariants(t *testing.T) {
	okRep, err := BalanceSinkhornTransport(PresetSinkhornKnoppSpec("certified_sinkhorn_marginals_balanced", "test-skn-ok"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_SINKHORN_MARGINALS_BALANCED" || !okRep.GateBalanced || !okRep.MarginalsConvergedOK || !okRep.EntropicDualityVerified || len(okRep.DominantCorridors) != 6 {
		t.Fatalf("unexpected certified report: %+v", okRep)
	}

	warnRep, err := BalanceSinkhornTransport(PresetSinkhornKnoppSpec("cross_region_failover_cost_near_cap_warn", "test-skn-warn"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_TRANSPORT_COST_NEAR_CAP" || !warnRep.GateBalanced || !warnRep.MarginalsConvergedOK {
		t.Fatalf("unexpected warn report: %+v", warnRep)
	}

	brkRep, err := BalanceSinkhornTransport(PresetSinkhornKnoppSpec("hall_support_zero_block_infeasible_breach", "test-skn-brk"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_SINKHORN_SUPPORT_INFEASIBLE" || brkRep.GateBalanced || brkRep.SupportHallFeasibleOK {
		t.Fatalf("unexpected breach report: %+v", brkRep)
	}
}
