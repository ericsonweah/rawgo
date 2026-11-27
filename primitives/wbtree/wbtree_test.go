package wbtree

import "testing"

func TestWBTreeDelta3Gamma2OrderStatisticsAndPresets(t *testing.T) {
	repOK, err := CertifyWBTree(PresetWBTreeSpec("certified_wbtree_delta3_gamma2_optimal", "clean-wbt"))
	if err != nil || !repOK.GateWBTreeSafe || repOK.Verdict != "CERTIFIED_WBTREE_DELTA3_GAMMA2_OPTIMAL" {
		t.Fatalf("unexpected clean report: err=%v rep=%+v", err, repOK)
	}
	if !repOK.DeltaThreeWeightBoundOK || !repOK.SubtreeSizeExactOK || !repOK.RankSelectBijectionOK {
		t.Fatalf("expected all WBTree invariants true, got %+v", repOK)
	}

	repWarn, err := CertifyWBTree(PresetWBTreeSpec("monotone_burst_rotation_near_cap_warn", "warn-wbt"))
	if err != nil || !repWarn.GateWBTreeSafe || repWarn.Verdict != "WARN_WBTREE_ROTATION_NEAR_CAP" {
		t.Fatalf("unexpected warn report: err=%v rep=%+v", err, repWarn)
	}

	repBreach, err := CertifyWBTree(PresetWBTreeSpec("excessive_weight_rotation_cap_breach", "breach-wbt"))
	if err != nil || repBreach.GateWBTreeSafe || repBreach.Verdict != "BREACH_WBTREE_ROTATION_CAP_EXCEEDED" {
		t.Fatalf("unexpected breach report: err=%v rep=%+v", err, repBreach)
	}
}
