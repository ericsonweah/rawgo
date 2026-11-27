package skiplist

import "testing"

func TestCertifySkipListPresets(t *testing.T) {
	okRep, err := CertifySkipList(PresetSkipListSpec("certified_skiplist_pugh_express_lanes_optimal", "prod-skip"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_PUGH_SKIPLIST_EXPRESS_OPTIMAL" || !okRep.GateSkipListSafe || !okRep.TowerSubsetSortedOK || !okRep.ExpressSpeedupVerified || !okRep.ExactLookupAgreementOK {
		t.Fatalf("expected CERTIFIED_PUGH_SKIPLIST_EXPRESS_OPTIMAL, got %+v", okRep)
	}

	warnRep, err := CertifySkipList(PresetSkipListSpec("sparse_upper_tower_skew_near_cap_warn", "warn-skip"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_SKIPLIST_TOWER_SKEW_NEAR_CAP" || !warnRep.GateSkipListSafe || !warnRep.ExactLookupAgreementOK {
		t.Fatalf("expected WARN_SKIPLIST_TOWER_SKEW_NEAR_CAP, got %+v", warnRep)
	}

	brkRep, err := CertifySkipList(PresetSkipListSpec("collapsed_level1_degenerate_chain_breach", "breach-skip"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_SKIPLIST_DEGENERATE_HOP_BREACH" || brkRep.GateSkipListSafe {
		t.Fatalf("expected VIOLATED_SKIPLIST_DEGENERATE_HOP_BREACH, got %+v", brkRep)
	}
}
