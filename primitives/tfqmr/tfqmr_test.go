package tfqmr

import "testing"

func TestScanTFQMRPresets(t *testing.T) {
	okSpec := PresetTFQMRSpec("certified_tfqmr_nonsymmetric_advection_converged", "test-tfq-ok")
	okRep, err := ScanTFQMR(okSpec)
	if err != nil {
		t.Fatalf("ScanTFQMR optimal failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_TFQMR_QUASI_MINIMAL_CONVERGED" || !okRep.GateTFQMRSafe {
		t.Fatalf("expected CERTIFIED_TFQMR_QUASI_MINIMAL_CONVERGED, got %+v", okRep)
	}
	if !okRep.NonSymmetricConfirmed || !okRep.MonotoneTauVerified || !okRep.FreundBoundHoldsVerified || okRep.TransposeCallsCount != 0 {
		t.Fatalf("unexpected TFQMR invariants: %+v", okRep)
	}

	warnSpec := PresetTFQMRSpec("strong_peclet_skew_drift_high_steps_warn", "test-tfq-warn")
	warnRep, err := ScanTFQMR(warnSpec)
	if err != nil {
		t.Fatalf("ScanTFQMR warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_HIGH_PECLET_NON_NORMAL_DRIFT" || !warnRep.GateTFQMRSafe {
		t.Fatalf("expected WARN_HIGH_PECLET_NON_NORMAL_DRIFT, got %+v", warnRep)
	}

	brkSpec := PresetTFQMRSpec("singular_drift_or_shadow_breakdown_breach", "test-tfq-breach")
	brkRep, err := ScanTFQMR(brkSpec)
	if err != nil {
		t.Fatalf("ScanTFQMR breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_SINGULAR_DRIFT_OR_TFQMR_BREAKDOWN" || brkRep.GateTFQMRSafe {
		t.Fatalf("expected VIOLATED_SINGULAR_DRIFT_OR_TFQMR_BREAKDOWN, got %+v", brkRep)
	}
}
