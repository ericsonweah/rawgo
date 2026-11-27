package lsmr

import "testing"

func TestScanLSMRPresets(t *testing.T) {
	okRep, err := ScanLSMR(PresetLSMRSpec("certified_lsmr_fong_saunders_monotone_optimal", "prod-lsmr"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_LSMR_MONOTONE_ARNORM_CONVERGED" || !okRep.GateLSMRSafe || !okRep.MonotoneArNormVerified || !okRep.BidiagonalOrthoVerified || !okRep.NormalEqStationaryOK {
		t.Fatalf("expected CERTIFIED_LSMR_MONOTONE_ARNORM_CONVERGED, got %+v", okRep)
	}

	warnRep, err := ScanLSMR(PresetLSMRSpec("collinear_damped_early_stop_near_cap_warn", "warn-lsmr"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_LSMR_HIGH_KAPPA_MONOTONE_DAMPED" || !warnRep.GateLSMRSafe || !warnRep.MonotoneArNormVerified {
		t.Fatalf("expected WARN_LSMR_HIGH_KAPPA_MONOTONE_DAMPED, got %+v", warnRep)
	}

	brkRep, err := ScanLSMR(PresetLSMRSpec("rank_deficient_1step_budget_breach", "breach-lsmr"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_LSMR_RANK_DEFICIENT_OR_STAGNATION" || brkRep.GateLSMRSafe || !brkRep.MonotoneArNormVerified {
		t.Fatalf("expected VIOLATED_LSMR_RANK_DEFICIENT_OR_STAGNATION (with monotone step 1), got %+v", brkRep)
	}
}
