package monotonechain

import "testing"

func TestCertifyMonotoneChainEnvelopePresets(t *testing.T) {
	okSpec := PresetMonotoneChainSpec("certified_monotone_chain_bichain_safe", "test-mch-ok")
	okRep, err := CertifyMonotoneChainEnvelope(okSpec)
	if err != nil {
		t.Fatalf("CertifyMonotoneChainEnvelope optimal failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_MONOTONE_CHAIN_ENVELOPE_SAFE" || !okRep.GateMonotoneChainSafe {
		t.Fatalf("expected CERTIFIED_MONOTONE_CHAIN_ENVELOPE_SAFE, got %+v", okRep)
	}
	if !okRep.MinkowskiSupportVerified || !okRep.StrictCCWChainsVerified || okRep.LowerChainVertices != 4 || okRep.UpperChainVertices != 4 || okRep.TotalHullVertices != 6 {
		t.Fatalf("unexpected Monotone Chain counts (4 lower + 4 upper -> 6 CCW): %+v", okRep)
	}

	warnSpec := PresetMonotoneChainSpec("upper_pareto_ridge_near_sla_cap_warn", "test-mch-warn")
	warnRep, err := CertifyMonotoneChainEnvelope(warnSpec)
	if err != nil {
		t.Fatalf("CertifyMonotoneChainEnvelope warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_UPPER_CHAIN_RIDGE_NEAR_SLA_CAP" || !warnRep.GateMonotoneChainSafe {
		t.Fatalf("expected WARN_UPPER_CHAIN_RIDGE_NEAR_SLA_CAP, got %+v", warnRep)
	}

	brkSpec := PresetMonotoneChainSpec("monotone_support_cone_sla_breach", "test-mch-breach")
	brkRep, err := CertifyMonotoneChainEnvelope(brkSpec)
	if err != nil {
		t.Fatalf("CertifyMonotoneChainEnvelope breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_MONOTONE_CHAIN_SLA_BREACH" || brkRep.GateMonotoneChainSafe {
		t.Fatalf("expected VIOLATED_MONOTONE_CHAIN_SLA_BREACH, got %+v", brkRep)
	}
}
