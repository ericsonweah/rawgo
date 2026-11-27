package zalgorithm

import "testing"

func TestScanZAlgorithmPresets(t *testing.T) {
	okRep, err := ScanZAlgorithm(PresetZAlgorithmSpec("certified_gusfield_zbox_motif_clean", "prod-zbox"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_GUSFIELD_ZBOX_LINEAR_CLEAN" || !okRep.GateZAlgorithmSafe || !okRep.ZArrayExactVerified || !okRep.LinearTwoNCompsVerified || !okRep.NaiveMotifAgreementOK {
		t.Fatalf("expected CERTIFIED_GUSFIELD_ZBOX_LINEAR_CLEAN, got %+v", okRep)
	}

	warnRep, err := ScanZAlgorithm(PresetZAlgorithmSpec("periodic_tandem_repeat_motif_near_cap_warn", "warn-zbox"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_ZBOX_PERIODIC_MOTIF_NEAR_CAP" || !warnRep.GateZAlgorithmSafe || !warnRep.ZArrayExactVerified {
		t.Fatalf("expected WARN_ZBOX_PERIODIC_MOTIF_NEAR_CAP, got %+v", warnRep)
	}

	brkRep, err := ScanZAlgorithm(PresetZAlgorithmSpec("critical_zbox_cascade_burst_breach", "breach-zbox"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_ZBOX_ANOMALY_BURST_BREACH" || brkRep.GateZAlgorithmSafe {
		t.Fatalf("expected VIOLATED_ZBOX_ANOMALY_BURST_BREACH, got %+v", brkRep)
	}
}
