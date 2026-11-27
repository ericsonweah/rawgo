package boruvka

import "testing"

func TestBoruvkaPresetsAndCutOptimality(t *testing.T) {
	okRep, err := SynthesizeBoruvkaForest(PresetBoruvkaSpec("certified_boruvka_mst_cut_optimal", "test-boruvka-ok"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_BORUVKA_MST_CUT_OPTIMAL" || !okRep.GateBroadcastSafe || !okRep.CutOptimalityVerified || !okRep.CyclePropertyVerified || !okRep.NMinus1BiconnectedOK {
		t.Fatalf("unexpected certified report: %+v", okRep)
	}

	warnRep, err := SynthesizeBoruvkaForest(PresetBoruvkaSpec("tight_bridge_reconnection_slack_warn", "test-boruvka-warn"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_MST_RECONNECT_SLACK_TIGHT" || !warnRep.GateBroadcastSafe || warnRep.BridgeEdgesCount < 1 {
		t.Fatalf("unexpected warn report: %+v", warnRep)
	}

	brkRep, err := SynthesizeBoruvkaForest(PresetBoruvkaSpec("disconnected_partition_spanning_breach", "test-boruvka-brk"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_DISCONNECTED_SPANNING_FOREST" || brkRep.GateBroadcastSafe || brkRep.ConnectedComponents < 2 {
		t.Fatalf("unexpected breach report: %+v", brkRep)
	}
}
