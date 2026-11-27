package treap

import "testing"

func TestCertifyTreapPresets(t *testing.T) {
	okRep, err := CertifyTreap(PresetTreapSpec("certified_treap_splitmix_logarithmic_optimal", "prod-treap"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_SEIDEL_ARAGON_TREAP_CANONICAL" || !okRep.GateTreapSafe || !okRep.BSTAndHeapInvariantOK || !okRep.OrderCanonicalVerified || !okRep.SplitMergeRoundTripOK {
		t.Fatalf("expected CERTIFIED_SEIDEL_ARAGON_TREAP_CANONICAL, got %+v", okRep)
	}

	warnRep, err := CertifyTreap(PresetTreapSpec("skewed_burst_priority_depth_near_cap_warn", "warn-treap"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_TREAP_PRIORITY_DEPTH_NEAR_CAP" || !warnRep.GateTreapSafe || !warnRep.OrderCanonicalVerified {
		t.Fatalf("expected WARN_TREAP_PRIORITY_DEPTH_NEAR_CAP, got %+v", warnRep)
	}

	brkRep, err := CertifyTreap(PresetTreapSpec("degenerate_monotone_priority_spine_breach", "breach-treap"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_TREAP_DEPTH_BUDGET_BREACH" || brkRep.GateTreapSafe || !brkRep.OrderCanonicalVerified {
		t.Fatalf("expected VIOLATED_TREAP_DEPTH_BUDGET_BREACH, got %+v", brkRep)
	}
}
