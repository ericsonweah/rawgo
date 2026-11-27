package boyermoore

import "testing"

func TestScanBoyerMoorePresets(t *testing.T) {
	okRep, err := ScanBoyerMoore(PresetBoyerMooreSpec("certified_boyer_moore_sublinear_telemetry_clean", "prod-bm"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_BOYER_MOORE_SUBLINEAR_CLEAN" || !okRep.GateBoyerMooreSafe || !okRep.SublinearSkipVerified || !okRep.NaiveOracleAgreementOK {
		t.Fatalf("expected CERTIFIED_BOYER_MOORE_SUBLINEAR_CLEAN, got %+v", okRep)
	}

	warnRep, err := ScanBoyerMoore(PresetBoyerMooreSpec("periodic_burst_retransmit_near_cap_warn", "warn-bm"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_BOYER_MOORE_PERIODIC_NEAR_CAP" || !warnRep.GateBoyerMooreSafe || !warnRep.NaiveOracleAgreementOK {
		t.Fatalf("expected WARN_BOYER_MOORE_PERIODIC_NEAR_CAP, got %+v", warnRep)
	}

	brkRep, err := ScanBoyerMoore(PresetBoyerMooreSpec("critical_oom_corruption_signature_breach", "breach-bm"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_BOYER_MOORE_ANOMALY_SIGNATURE_BREACH" || brkRep.GateBoyerMooreSafe {
		t.Fatalf("expected VIOLATED_BOYER_MOORE_ANOMALY_SIGNATURE_BREACH, got %+v", brkRep)
	}
}
