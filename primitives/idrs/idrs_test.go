package idrs

import "testing"

func TestScanIDRSPresets(t *testing.T) {
	cert, err := ScanIDRS(PresetIDRSSpec("certified_idrs_sonneveld_subspace_converged", "prod-idrs"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if cert.Verdict != "CERTIFIED_IDRS_SONNEVELD_SUBSPACE_CONVERGED" || !cert.GateIDRSSafe {
		t.Fatalf("unexpected certified verdict: %+v", cert)
	}
	if !cert.ZeroTransposeVerified || cert.AdjointMatVecsAT != 0 || !cert.ResidualConvergedVerified {
		t.Fatalf("expected 0 transpose calls and exact convergence: %+v", cert)
	}

	warnRep, err := ScanIDRS(PresetIDRSSpec("high_advection_skew_sonneveld_warn", "warn-idrs"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_SONNEVELD_SHADOW_SKEW_OR_SMALL_OMEGA" || !warnRep.GateIDRSSafe {
		t.Fatalf("unexpected warn verdict: %+v", warnRep)
	}

	breach, err := ScanIDRS(PresetIDRSSpec("rank_deficient_shadow_stagnation_breach", "breach-idrs"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if breach.Verdict != "VIOLATED_IDRS_SHADOW_DEFICIENCY_OR_STAGNATION" || breach.GateIDRSSafe {
		t.Fatalf("unexpected breach verdict: %+v", breach)
	}
}
