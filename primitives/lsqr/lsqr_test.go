package lsqr

import "testing"

func TestScanLSQRPresets(t *testing.T) {
	okRep, err := ScanLSQR(PresetLSQRSpec("certified_lsqr_golub_kahan_damped_optimal", "prod-lsqr"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_LSQR_GOLUB_KAHAN_CONVERGED" || !okRep.GateLSQRSafe || !okRep.NormalEqStationaryOK || !okRep.BidiagonalOrthoOK() {
		t.Fatalf("expected CERTIFIED_LSQR_GOLUB_KAHAN_CONVERGED, got %+v", okRep)
	}

	warnRep, err := ScanLSQR(PresetLSQRSpec("ill_conditioned_collinear_tomography_warn", "warn-lsqr"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_LSQR_HIGH_KAPPA_DAMPING_NEAR_CAP" || !warnRep.GateLSQRSafe || !warnRep.NormalEqStationaryOK {
		t.Fatalf("expected WARN_LSQR_HIGH_KAPPA_DAMPING_NEAR_CAP, got %+v", warnRep)
	}

	brkRep, err := ScanLSQR(PresetLSQRSpec("rank_deficient_underbudget_stagnation_breach", "breach-lsqr"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_LSQR_RANK_DEFICIENT_OR_STAGNATION" || brkRep.GateLSQRSafe {
		t.Fatalf("expected VIOLATED_LSQR_RANK_DEFICIENT_OR_STAGNATION, got %+v", brkRep)
	}
}

func (r *LSQRReport) BidiagonalOrthoOK() bool {
	return r.BidiagonalOrthoVerified
}
