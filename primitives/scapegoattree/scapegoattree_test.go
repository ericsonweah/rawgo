package scapegoattree

import "testing"

func TestScapegoatTreeAlphaBalanceAndPresets(t *testing.T) {
	repOK, err := CertifyScapegoatTree(PresetScapegoatSpec("certified_scapegoat_alpha_balanced_optimal", "clean-sgt"))
	if err != nil || !repOK.GateScapegoatSafe || repOK.Verdict != "CERTIFIED_SCAPEGOAT_ALPHA_BALANCED_OPTIMAL" {
		t.Fatalf("unexpected clean report: err=%v rep=%+v", err, repOK)
	}
	if !repOK.ZeroPerNodeMetadataOK || !repOK.AlphaHeightBoundOK || !repOK.SortedInorderExactOK {
		t.Fatalf("expected all Scapegoat invariants true, got %+v", repOK)
	}

	repWarn, err := CertifyScapegoatTree(PresetScapegoatSpec("sequential_burst_scapegoat_rebuild_warn", "warn-sgt"))
	if err != nil || !repWarn.GateScapegoatSafe || repWarn.Verdict != "WARN_SCAPEGOAT_REBUILD_NEAR_CAP" {
		t.Fatalf("unexpected warn report: err=%v rep=%+v", err, repWarn)
	}

	repBreach, err := CertifyScapegoatTree(PresetScapegoatSpec("adversarial_skew_rebuild_cap_breach", "breach-sgt"))
	if err != nil || repBreach.GateScapegoatSafe || repBreach.Verdict != "BREACH_SCAPEGOAT_REBUILD_CAP_EXCEEDED" {
		t.Fatalf("unexpected breach report: err=%v rep=%+v", err, repBreach)
	}
}
