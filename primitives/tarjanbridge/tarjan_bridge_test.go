package tarjanbridge

import "testing"

func TestCertifyTarjanBridgeResiliencePresets(t *testing.T) {
	okSpec := PresetTarjanBridgeSpec("certified_biconnected_zero_spof_fabric", "test-tjb-ok")
	okRep, err := CertifyTarjanBridgeResilience(okSpec)
	if err != nil {
		t.Fatalf("CertifyTarjanBridgeResilience optimal failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_TARJAN_BICONNECTED_ZERO_SPOF" || !okRep.GateTarjanBridgeSafe {
		t.Fatalf("expected CERTIFIED_TARJAN_BICONNECTED_ZERO_SPOF, got %+v", okRep)
	}
	if !okRep.ZeroBridgeBiconnectedOK || !okRep.LowlinkDeletionVerified || okRep.BridgesCount != 0 || okRep.ArticulationHostsCount != 0 {
		t.Fatalf("unexpected biconnected invariants: %+v", okRep)
	}

	warnSpec := PresetTarjanBridgeSpec("leaf_tether_single_articulation_warn", "test-tjb-warn")
	warnRep, err := CertifyTarjanBridgeResilience(warnSpec)
	if err != nil {
		t.Fatalf("CertifyTarjanBridgeResilience warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_ARTICULATION_OR_LEAF_BRIDGE_EXPOSED" || !warnRep.GateTarjanBridgeSafe || warnRep.BridgesCount != 1 || warnRep.ArticulationHostsCount != 1 || !warnRep.LowlinkDeletionVerified {
		t.Fatalf("expected WARN_ARTICULATION_OR_LEAF_BRIDGE_EXPOSED with 1 bridge & 1 articulation, got %+v", warnRep)
	}

	brkSpec := PresetTarjanBridgeSpec("spine_isthmus_split_or_partition_breach", "test-tjb-breach")
	brkRep, err := CertifyTarjanBridgeResilience(brkSpec)
	if err != nil {
		t.Fatalf("CertifyTarjanBridgeResilience breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_CRITICAL_BRIDGE_OR_PARTITION_BREACH" || brkRep.GateTarjanBridgeSafe || brkRep.LargestTwoEdgeBlockHosts != 4 || !brkRep.LowlinkDeletionVerified {
		t.Fatalf("expected VIOLATED_CRITICAL_BRIDGE_OR_PARTITION_BREACH with 4/8 split, got %+v", brkRep)
	}
}
