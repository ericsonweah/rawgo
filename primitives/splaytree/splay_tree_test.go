package splaytree

import "testing"

func TestCertifySplayTreePresets(t *testing.T) {
	okRep, err := CertifySplayTree(PresetSplayTreeSpec("certified_splay_working_set_zipf_optimal", "prod-splay"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_SLEATOR_TARJAN_WORKING_SET_OPTIMAL" || !okRep.GateSplaySafe || !okRep.AccessLemmaBoundVerified || !okRep.BSTInOrderVerified {
		t.Fatalf("expected CERTIFIED_SLEATOR_TARJAN_WORKING_SET_OPTIMAL, got %+v", okRep)
	}

	warnRep, err := CertifySplayTree(PresetSplayTreeSpec("uniform_churn_working_set_near_cap_warn", "warn-splay"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_SPLAY_WORKING_SET_CHURN_NEAR_CAP" || !warnRep.GateSplaySafe || !warnRep.AccessLemmaBoundVerified {
		t.Fatalf("expected WARN_SPLAY_WORKING_SET_CHURN_NEAR_CAP, got %+v", warnRep)
	}

	brkRep, err := CertifySplayTree(PresetSplayTreeSpec("adversarial_deep_comb_latency_cap_breach", "breach-splay"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_SPLAY_ROTATION_BUDGET_BREACH" || brkRep.GateSplaySafe || !brkRep.AccessLemmaBoundVerified {
		t.Fatalf("expected VIOLATED_SPLAY_ROTATION_BUDGET_BREACH (with Access Lemma still valid), got %+v", brkRep)
	}
}
