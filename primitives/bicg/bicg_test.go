package bicg

import "testing"

func TestScanBiCGPresets(t *testing.T) {
	cert, err := ScanBiCG(PresetBiCGSpec("certified_bicg_fletcher_dual_converged", "prod-bicg"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if cert.Verdict != "CERTIFIED_BICG_FLETCHER_DUAL_CONVERGED" || !cert.GateBiCGSafe {
		t.Fatalf("unexpected certified verdict: %+v", cert)
	}
	if !cert.BiOrthogonalityVerified || !cert.ABiconjugacyVerified || !cert.DualSystemConvergedOK {
		t.Fatalf("expected dual biconjugate invariants to hold: %+v", cert)
	}

	warnRep, err := ScanBiCG(PresetBiCGSpec("high_skew_biconjugate_near_cap_warn", "warn-bicg"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_BICG_PIVOT_NEAR_BREAKDOWN_OR_SKEW" || !warnRep.GateBiCGSafe {
		t.Fatalf("unexpected warn verdict: %+v", warnRep)
	}

	breach, err := ScanBiCG(PresetBiCGSpec("lanczos_orthogonal_shadow_breakdown_breach", "breach-bicg"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if breach.Verdict != "VIOLATED_BICG_LANCZOS_BREAKDOWN_OR_STAGNATION" || breach.GateBiCGSafe {
		t.Fatalf("unexpected breach verdict: %+v", breach)
	}
}
