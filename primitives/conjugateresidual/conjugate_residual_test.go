package conjugateresidual

import "testing"

func TestScanConjugateResidualPresets(t *testing.T) {
	okSpec := PresetConjugateResidualSpec("certified_cr_indefinite_conservation_converged", "test-cjr-ok")
	okRep, err := ScanConjugateResidual(okSpec)
	if err != nil {
		t.Fatalf("ScanConjugateResidual optimal failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_CONJUGATE_RESIDUAL_MONOTONIC_CONVERGED" || !okRep.GateCRSafe {
		t.Fatalf("expected CERTIFIED_CONJUGATE_RESIDUAL_MONOTONIC_CONVERGED, got %+v", okRep)
	}
	if !okRep.IndefiniteOperatorVerified || !okRep.MonotonicResidualVerified || !okRep.ResidualConvergedVerified || okRep.NegativeEigenCount != 2 {
		t.Fatalf("unexpected CR indefinite invariants: %+v", okRep)
	}

	warnSpec := PresetConjugateResidualSpec("ill_conditioned_indefinite_high_kappa_warn", "test-cjr-warn")
	warnRep, err := ScanConjugateResidual(warnSpec)
	if err != nil {
		t.Fatalf("ScanConjugateResidual warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_INDEFINITE_HIGH_KAPPA_OR_NEAR_ISOTROPIC" || !warnRep.GateCRSafe {
		t.Fatalf("expected WARN_INDEFINITE_HIGH_KAPPA_OR_NEAR_ISOTROPIC, got %+v", warnRep)
	}

	brkSpec := PresetConjugateResidualSpec("singular_nullspace_or_isotropic_breakdown_breach", "test-cjr-breach")
	brkRep, err := ScanConjugateResidual(brkSpec)
	if err != nil {
		t.Fatalf("ScanConjugateResidual breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_SINGULAR_KERNEL_OR_CR_BREAKDOWN" || brkRep.GateCRSafe || brkRep.ZeroEigenCount < 1 {
		t.Fatalf("expected VIOLATED_SINGULAR_KERNEL_OR_CR_BREAKDOWN, got %+v", brkRep)
	}
}
