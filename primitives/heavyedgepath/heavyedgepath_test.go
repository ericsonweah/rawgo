package heavyedgepath

import "testing"

func TestHeavyLightPathDecompositionOracleAndPresets(t *testing.T) {
	clean, err := CertifyHeavyEdgePath(PresetHeavyEdgeSpec("certified_heavy_light_sleator_tarjan_optimal", "hld-clean"))
	if err != nil {
		t.Fatalf("CertifyHeavyEdgePath clean: %v", err)
	}
	if clean.Verdict != "CERTIFIED_HEAVY_LIGHT_PATH_OPTIMAL" || !clean.GateHeavyEdgeSafe || !clean.LightEdgeLogBoundOK || !clean.ContiguousDFSIntervalOK || !clean.BFSPathSubtreeOracleOK {
		t.Fatalf("unexpected clean HLD report: %+v", clean)
	}

	warnRep, err := CertifyHeavyEdgePath(PresetHeavyEdgeSpec("cross_chain_reroute_near_cap_warn", "hld-warn"))
	if err != nil {
		t.Fatalf("CertifyHeavyEdgePath warn: %v", err)
	}
	if warnRep.Verdict != "WARN_HEAVY_LIGHT_CHAIN_NEAR_CAP" || !warnRep.GateHeavyEdgeSafe {
		t.Fatalf("unexpected warn HLD report: %+v", warnRep)
	}

	brkRep, err := CertifyHeavyEdgePath(PresetHeavyEdgeSpec("adversarial_light_hop_cap_breach", "hld-breach"))
	if err != nil {
		t.Fatalf("CertifyHeavyEdgePath breach: %v", err)
	}
	if brkRep.Verdict != "BREACH_HEAVY_LIGHT_SEGMENT_CAP" || brkRep.GateHeavyEdgeSafe {
		t.Fatalf("unexpected breach HLD report: %+v", brkRep)
	}
}
