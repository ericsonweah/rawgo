package linkcuttree

import "testing"

func TestLinkCutSleatorTarjanDynamicForestAndPresets(t *testing.T) {
	repOK, err := CertifyLinkCutTree(PresetLinkCutSpec("certified_linkcut_sleator_tarjan_optimal", "clean-lct"))
	if err != nil || !repOK.GateLinkCutSafe || repOK.Verdict != "CERTIFIED_LINKCUT_SLEATOR_TARJAN_OPTIMAL" {
		t.Fatalf("unexpected clean report: err=%v rep=%+v", err, repOK)
	}
	if !repOK.AcyclicForestInvariantOK || !repOK.SplayPathAggExactOK || !repOK.ConnectedComponentsSyncOK {
		t.Fatalf("expected all Link-Cut invariants true: %+v", repOK)
	}

	repWarn, err := CertifyLinkCutTree(PresetLinkCutSpec("access_reroute_rotation_near_cap_warn", "warn-lct"))
	if err != nil || !repWarn.GateLinkCutSafe || repWarn.Verdict != "WARN_LINKCUT_ACCESS_ROTATION_NEAR_CAP" {
		t.Fatalf("unexpected warn report: err=%v rep=%+v", err, repWarn)
	}

	repBrk, err := CertifyLinkCutTree(PresetLinkCutSpec("adversarial_flip_splay_cap_breach", "brk-lct"))
	if err != nil || repBrk.GateLinkCutSafe || repBrk.Verdict != "BREACH_LINKCUT_SPLAY_CAP_EXCEEDED" {
		t.Fatalf("unexpected breach report: err=%v rep=%+v", err, repBrk)
	}
}
