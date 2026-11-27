package spfa

import "testing"

func TestCertifySPFAPresets(t *testing.T) {
	okRep, err := CertifySPFA(PresetSPFASpec("certified_spfa_slf_lll_peering_optimal", "prod-spfa"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_SPFA_SLF_LLL_SHORTEST_TREE_OPTIMAL" || !okRep.GateSPFASafe {
		t.Fatalf("expected CERTIFIED_SPFA_SLF_LLL_SHORTEST_TREE_OPTIMAL, got %+v", okRep)
	}
	if okRep.NegativeCycleDetected || !okRep.OptimalityTriangleOK || !okRep.BellmanFordAgreementOK || okRep.SPFAEdgeInspections >= okRep.BellmanFordInspections {
		t.Fatalf("expected optimal cycle-free SPFA beating Bellman-Ford inspections, got %+v", okRep)
	}

	warnRep, err := CertifySPFA(PresetSPFASpec("spfa_requeue_churn_near_sla_cap_warn", "warn-spfa"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_SPFA_REQUEUE_CHURN_NEAR_SLA_CAP" || !warnRep.GateSPFASafe || !warnRep.BellmanFordAgreementOK {
		t.Fatalf("expected WARN_SPFA_REQUEUE_CHURN_NEAR_SLA_CAP, got %+v", warnRep)
	}

	brkRep, err := CertifySPFA(PresetSPFASpec("spfa_negative_credit_routing_loop_breach", "breach-spfa"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_SPFA_NEGATIVE_CYCLE_OR_SLA_BREACH" || brkRep.GateSPFASafe || !brkRep.NegativeCycleDetected || brkRep.NegativeCycleWeightMS >= 0 {
		t.Fatalf("expected VIOLATED_SPFA_NEGATIVE_CYCLE_OR_SLA_BREACH with negative cycle witness, got %+v", brkRep)
	}
}
