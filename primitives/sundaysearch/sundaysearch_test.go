package sundaysearch_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/sundaysearch"
)

func TestSundayQuickSearchShiftMPlus1AndPresets(t *testing.T) {
	tbl, err := sundaysearch.BuildShiftTable([]byte("ABCD"))
	if err != nil {
		t.Fatalf("BuildShiftTable: %v", err)
	}
	if tbl['Z'] != 5 || tbl['A'] != 4 || tbl['D'] != 1 {
		t.Fatalf("expected Sunday m+1 shift invariants (Z=5, A=4, D=1), got Z=%d A=%d D=%d", tbl['Z'], tbl['A'], tbl['D'])
	}

	clean, err := sundaysearch.CertifySundaySearch(sundaysearch.PresetSundaySpec("certified_sunday_quicksearch_stream_clean", "test-sunday-clean"))
	if err != nil {
		t.Fatalf("CertifySundaySearch(clean): %v", err)
	}
	if !clean.GateSundaySafe || clean.Verdict != "CERTIFIED_SUNDAY_QUICKSEARCH_CLEAN" || !clean.MaxShiftMPlus1Verified || !clean.SublinearByteSkipVerified || !clean.NaiveOracleAgreementOK {
		t.Fatalf("unexpected clean report: %+v", clean)
	}
	if clean.SublinearSkipRatioPct < 60.0 {
		t.Fatalf("expected >60%% sublinear byte skip ratio, got %.1f%%", clean.SublinearSkipRatioPct)
	}

	warnRep, err := sundaysearch.CertifySundaySearch(sundaysearch.PresetSundaySpec("dense_window_short_shift_near_cap_warn", "test-sunday-warn"))
	if err != nil {
		t.Fatalf("CertifySundaySearch(warn): %v", err)
	}
	if !warnRep.GateSundaySafe || warnRep.Verdict != "WARN_SUNDAY_SHORT_SHIFT_NEAR_CAP" || warnRep.ShortShiftWarnMatches == 0 {
		t.Fatalf("unexpected warn report: %+v", warnRep)
	}

	breach, err := sundaysearch.CertifySundaySearch(sundaysearch.PresetSundaySpec("critical_payload_tamper_signature_breach", "test-sunday-breach"))
	if err != nil {
		t.Fatalf("CertifySundaySearch(breach): %v", err)
	}
	if breach.GateSundaySafe || breach.Verdict != "BREACH_SUNDAY_CRITICAL_TAMPER_SIGNATURE" || breach.CriticalBreachMatches == 0 {
		t.Fatalf("unexpected breach report: %+v", breach)
	}
}
