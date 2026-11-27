package avltree

import "testing"

func TestCertifyAVLTreePresets(t *testing.T) {
	okRep, err := CertifyAVLTree(PresetAVLTreeSpec("certified_avl_balanced_interpop_optimal", "prod-avl"))
	if err != nil {
		t.Fatalf("clean preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_AVL_STRICT_HEIGHT_OPTIMAL" || !okRep.GateAVLSafe || !okRep.StrictAVLBalanceVerified || !okRep.WorstCaseFibonacciBoundOK {
		t.Fatalf("expected CERTIFIED_AVL_STRICT_HEIGHT_OPTIMAL, got %+v", okRep)
	}
	if okRep.LLRotationsCount == 0 || okRep.RRRotationsCount == 0 || okRep.LRRotationsCount == 0 || okRep.RLRotationsCount == 0 {
		t.Fatalf("expected all 4 rotation classes (LL, RR, LR, RL) exercised, got %+v", okRep)
	}

	warnRep, err := CertifyAVLTree(PresetAVLTreeSpec("fibonacci_skew_rotation_storm_near_cap_warn", "warn-avl"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_AVL_ROTATION_CHURN_NEAR_CAP" || !warnRep.GateAVLSafe || !warnRep.StrictAVLBalanceVerified {
		t.Fatalf("expected WARN_AVL_ROTATION_CHURN_NEAR_CAP, got %+v", warnRep)
	}

	brkRep, err := CertifyAVLTree(PresetAVLTreeSpec("excessive_rebalance_churn_cap_breach", "breach-avl"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_AVL_REBALANCE_BUDGET_BREACH" || brkRep.GateAVLSafe || !brkRep.StrictAVLBalanceVerified {
		t.Fatalf("expected VIOLATED_AVL_REBALANCE_BUDGET_BREACH with intact AVL balance, got %+v", brkRep)
	}
}
