package shiftor

import "testing"

func TestShiftOrPresetsAndMax64BitBoundary(t *testing.T) {
	clean, err := CertifyShiftOr(PresetShiftOrSpec("certified_shiftor_bitparallel_stream_clean", "test-shiftor"))
	if err != nil {
		t.Fatalf("clean preset failed: %v", err)
	}
	if clean.Verdict != "CERTIFIED_SHIFTOR_BITPARALLEL_CLEAN" || !clean.GateShiftOrSafe || !clean.BitMaskWidthBoundOK || !clean.ZeroBranchWordOpsOK || !clean.NaiveOracleAgreementOK {
		t.Fatalf("unexpected clean report: %+v", clean)
	}

	warnRep, err := CertifyShiftOr(PresetShiftOrSpec("dense_mask_drift_signature_near_cap_warn", "warn-shiftor"))
	if err != nil || warnRep.Verdict != "WARN_SHIFTOR_DRIFT_NEAR_CAP" || !warnRep.GateShiftOrSafe {
		t.Fatalf("unexpected warn report: err=%v rep=%+v", err, warnRep)
	}

	breachRep, err := CertifyShiftOr(PresetShiftOrSpec("critical_frame_tamper_bitmask_breach", "breach-shiftor"))
	if err != nil || breachRep.Verdict != "BREACH_SHIFTOR_CRITICAL_TAMPER_SIGNATURE" || breachRep.GateShiftOrSafe {
		t.Fatalf("unexpected breach report: err=%v rep=%+v", err, breachRep)
	}

	// Verify exact 64-byte boundary pattern works and 65-byte rejects cleanly
	pat64 := []byte("0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF")
	text := append(append([]byte("prefix::"), pat64...), []byte("::middle::")...)
	text = append(text, pat64...)
	hits, ops, maskOK, _, err := SearchShiftOr(text, pat64)
	if err != nil || !maskOK || ops != len(text) || len(hits) != 2 || hits[0] != 8 {
		t.Fatalf("64-byte boundary pattern mismatch: err=%v maskOK=%v ops=%d hits=%v", err, maskOK, ops, hits)
	}
	if _, _, _, _, err := SearchShiftOr(text, append(pat64, 'X')); err == nil {
		t.Fatalf("expected >64-byte pattern to return error")
	}
}
