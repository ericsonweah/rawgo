package kmp

import "testing"

func TestCertifyKMPPresets(t *testing.T) {
	okRep, err := CertifyKMP(PresetKMPSpec("certified_kmp_border_frame_sync_clean", "prod-kmp"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_KMP_BORDER_LINEAR_CLEAN" || !okRep.GateKMPSafe || !okRep.BorderMaximalityVerified || !okRep.LinearTwoNBoundVerified || !okRep.NaiveSubstringAgreementOK {
		t.Fatalf("expected CERTIFIED_KMP_BORDER_LINEAR_CLEAN, got %+v", okRep)
	}

	warnRep, err := CertifyKMP(PresetKMPSpec("periodic_self_overlap_fallback_near_cap_warn", "warn-kmp"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_KMP_BORDER_FALLBACK_NEAR_CAP" || !warnRep.GateKMPSafe || !warnRep.LinearTwoNBoundVerified {
		t.Fatalf("expected WARN_KMP_BORDER_FALLBACK_NEAR_CAP, got %+v", warnRep)
	}

	brkRep, err := CertifyKMP(PresetKMPSpec("critical_frame_desync_or_ioc_breach", "breach-kmp"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_KMP_FRAME_DESYNC_OR_IOC_BREACH" || brkRep.GateKMPSafe {
		t.Fatalf("expected VIOLATED_KMP_FRAME_DESYNC_OR_IOC_BREACH, got %+v", brkRep)
	}
}
