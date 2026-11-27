package cgs

import "testing"

func TestScanCGSPresets(t *testing.T) {
	okSpec := PresetCGSSpec("certified_cgs_polynomial_squared_converged", "test-cgs-ok")
	okRep, err := ScanCGS(okSpec)
	if err != nil {
		t.Fatalf("ScanCGS optimal failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_CGS_POLYNOMIAL_SQUARED_CONVERGED" || !okRep.GateCGSSafe {
		t.Fatalf("expected CERTIFIED_CGS_POLYNOMIAL_SQUARED_CONVERGED, got %+v", okRep)
	}
	if !okRep.NonSymmetricConfirmed || !okRep.ZeroTransposeVerified || okRep.TransposeCallsCount != 0 || okRep.EffectivePolynomialDegree != 2*okRep.CGSStepsRun {
		t.Fatalf("unexpected Sonneveld CGS invariants: %+v", okRep)
	}

	warnSpec := PresetCGSSpec("nonnormal_transient_spike_overshoot_warn", "test-cgs-warn")
	warnRep, err := ScanCGS(warnSpec)
	if err != nil {
		t.Fatalf("ScanCGS warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_TRANSIENT_CGS_SPIKE_OR_HIGH_SKEW" || !warnRep.GateCGSSafe {
		t.Fatalf("expected WARN_TRANSIENT_CGS_SPIKE_OR_HIGH_SKEW, got %+v", warnRep)
	}

	brkSpec := PresetCGSSpec("orthogonal_shadow_breakdown_or_singular_breach", "test-cgs-breach")
	brkRep, err := ScanCGS(brkSpec)
	if err != nil {
		t.Fatalf("ScanCGS breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_CGS_SHADOW_BREAKDOWN_OR_DIVERGENCE" || brkRep.GateCGSSafe {
		t.Fatalf("expected VIOLATED_CGS_SHADOW_BREAKDOWN_OR_DIVERGENCE, got %+v", brkRep)
	}
}
