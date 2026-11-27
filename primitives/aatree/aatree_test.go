package aatree

import "testing"

func TestAATreeSkewSplitInvariantsAndPresets(t *testing.T) {
	opt, err := CertifyAATree(PresetAATreeSpec("certified_aatree_skew_split_optimal", "test-aatree"))
	if err != nil {
		t.Fatalf("optimal preset failed: %v", err)
	}
	if opt.Verdict != "CERTIFIED_AATREE_LEVEL_BALANCED_OPTIMAL" || !opt.GateAATreeSafe || !opt.NoLeftHorizontalLinksOK || !opt.NoDoubleRightHorizontalOK || !opt.LevelStepInvariantsOK || !opt.SortedInorderExactOK {
		t.Fatalf("unexpected optimal report: %+v", opt)
	}

	warnRep, err := CertifyAATree(PresetAATreeSpec("ascending_route_burst_split_near_cap_warn", "warn-aatree"))
	if err != nil || warnRep.Verdict != "WARN_AATREE_SKEW_SPLIT_NEAR_CAP" || !warnRep.GateAATreeSafe {
		t.Fatalf("unexpected warn report: err=%v rep=%+v", err, warnRep)
	}

	breachRep, err := CertifyAATree(PresetAATreeSpec("excessive_skew_split_churn_cap_breach", "breach-aatree"))
	if err != nil || breachRep.Verdict != "BREACH_AATREE_REBALANCE_CAP_EXCEEDED" || breachRep.GateAATreeSafe {
		t.Fatalf("unexpected breach report: err=%v rep=%+v", err, breachRep)
	}
}
