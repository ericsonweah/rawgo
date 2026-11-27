package bplustree

import "testing"

func TestBPlusTreeLinkedLeafRangeScansAndPresets(t *testing.T) {
	clean, err := ScanBPlusTree(PresetBPlusSpec("certified_bplustree_linked_leaf_clean", "test-bplus"))
	if err != nil {
		t.Fatalf("clean preset failed: %v", err)
	}
	if clean.Verdict != "CERTIFIED_BPLUSTREE_RANGE_INDEX_CLEAN" || !clean.GateBPlusSafe || !clean.UniformLeafDepthOK || !clean.NodeOccupancyBoundsOK || !clean.LinkedLeafRangeExactOK {
		t.Fatalf("unexpected clean report: %+v", clean)
	}

	warnRep, err := ScanBPlusTree(PresetBPlusSpec("burst_leaf_split_anomaly_near_cap_warn", "warn-bplus"))
	if err != nil || warnRep.Verdict != "WARN_BPLUSTREE_SPLIT_CHURN_NEAR_CAP" || !warnRep.GateBPlusSafe {
		t.Fatalf("unexpected warn report: err=%v rep=%+v", err, warnRep)
	}

	breachRep, err := ScanBPlusTree(PresetBPlusSpec("critical_window_anomaly_density_breach", "breach-bplus"))
	if err != nil || breachRep.Verdict != "BREACH_BPLUSTREE_WINDOW_ANOMALY_CAP" || breachRep.GateBPlusSafe {
		t.Fatalf("unexpected breach report: err=%v rep=%+v", err, breachRep)
	}
}
