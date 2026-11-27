package horspool

import "testing"

func TestCertifyHorspoolPresets(t *testing.T) {
	okRep, err := CertifyHorspool(PresetHorspoolSpec("certified_horspool_sublinear_stream_clean", "prod-horspool"))
	if err != nil {
		t.Fatalf("clean preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_HORSPOOL_SUBLINEAR_SHIFT_CLEAN" || !okRep.GateHorspoolSafe || !okRep.ShiftTableStrictlyPositiveOK || !okRep.SublinearByteSkipVerified || !okRep.NaiveOracleAgreementOK {
		t.Fatalf("expected CERTIFIED_HORSPOOL_SUBLINEAR_SHIFT_CLEAN, got %+v", okRep)
	}

	warnRep, err := CertifyHorspool(PresetHorspoolSpec("short_shift_repetitive_tail_near_cap_warn", "warn-horspool"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_HORSPOOL_SHORT_SHIFT_NEAR_CAP" || !warnRep.GateHorspoolSafe || !warnRep.NaiveOracleAgreementOK {
		t.Fatalf("expected WARN_HORSPOOL_SHORT_SHIFT_NEAR_CAP, got %+v", warnRep)
	}

	brkRep, err := CertifyHorspool(PresetHorspoolSpec("critical_frame_tamper_signature_breach", "breach-horspool"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_HORSPOOL_TAMPER_SIGNATURE_BREACH" || brkRep.GateHorspoolSafe {
		t.Fatalf("expected VIOLATED_HORSPOOL_TAMPER_SIGNATURE_BREACH, got %+v", brkRep)
	}
}
