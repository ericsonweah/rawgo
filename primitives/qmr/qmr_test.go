package qmr

import "testing"

func TestScanQMRPresets(t *testing.T) {
	okSpec := PresetQMRSpec("certified_qmr_bilanczos_quasiminimal_converged", "test-qmr-ok")
	okRep, err := ScanQMR(okSpec)
	if err != nil {
		t.Fatalf("ScanQMR optimal failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_QMR_BILANCZOS_QUASIMINIMAL_CONVERGED" || !okRep.GateQMRSafe {
		t.Fatalf("expected CERTIFIED_QMR_BILANCZOS_QUASIMINIMAL_CONVERGED, got %+v", okRep)
	}
	if !okRep.BiOrthogonalityVerified || !okRep.MonotoneQuasiResVerified || !okRep.QMRBoundHoldsVerified || okRep.AdjointMatVecsAT < 1 {
		t.Fatalf("unexpected Freund-Nachtigal QMR invariants: %+v", okRep)
	}

	warnSpec := PresetQMRSpec("near_serious_breakdown_skew_bilanczos_warn", "test-qmr-warn")
	warnRep, err := ScanQMR(warnSpec)
	if err != nil {
		t.Fatalf("ScanQMR warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_NEAR_BREAKDOWN_DELTA_OR_HIGH_SKEW" || !warnRep.GateQMRSafe {
		t.Fatalf("expected WARN_NEAR_BREAKDOWN_DELTA_OR_HIGH_SKEW, got %+v", warnRep)
	}

	brkSpec := PresetQMRSpec("lanczos_shadow_orthogonality_breakdown_breach", "test-qmr-breach")
	brkRep, err := ScanQMR(brkSpec)
	if err != nil {
		t.Fatalf("ScanQMR breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_QMR_SERIOUS_BREAKDOWN_OR_STAGNATION" || brkRep.GateQMRSafe {
		t.Fatalf("expected VIOLATED_QMR_SERIOUS_BREAKDOWN_OR_STAGNATION, got %+v", brkRep)
	}
}
