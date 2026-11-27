package bndm

import "testing"

func TestBNDMPresetsAndOverlappingPeriodicPatterns(t *testing.T) {
	clean, err := CertifyBNDM(PresetBNDMSpec("certified_bndm_backward_dawg_clean", "test-bndm"))
	if err != nil {
		t.Fatalf("clean preset failed: %v", err)
	}
	if clean.Verdict != "CERTIFIED_BNDM_SUBLINEAR_DAWG_CLEAN" || !clean.GateBNDMSafe || !clean.ReverseBitmaskValidOK || !clean.SublinearByteSkipVerified || !clean.NaiveOracleAgreementOK {
		t.Fatalf("unexpected clean report: %+v", clean)
	}

	warnRep, err := CertifyBNDM(PresetBNDMSpec("short_prefix_leap_churn_near_cap_warn", "warn-bndm"))
	if err != nil || warnRep.Verdict != "WARN_BNDM_SHORT_LEAP_NEAR_CAP" || !warnRep.GateBNDMSafe {
		t.Fatalf("unexpected warn report: err=%v rep=%+v", err, warnRep)
	}

	breachRep, err := CertifyBNDM(PresetBNDMSpec("critical_frame_tamper_bndm_breach", "breach-bndm"))
	if err != nil || breachRep.Verdict != "BREACH_BNDM_CRITICAL_TAMPER_SIGNATURE" || breachRep.GateBNDMSafe {
		t.Fatalf("unexpected breach report: err=%v rep=%+v", err, breachRep)
	}

	// Verify overlapping periodic matches ("ABAB" in "ABABABAB") match naive oracle exactly
	hits, _, _, _, maskOK, err := SearchBNDM([]byte("ZZABABABABYY"), []byte("ABAB"))
	if err != nil || !maskOK || len(hits) != 3 || hits[0] != 2 || hits[1] != 4 || hits[2] != 6 {
		t.Fatalf("overlapping BNDM mismatch: err=%v maskOK=%v hits=%v", err, maskOK, hits)
	}
}
