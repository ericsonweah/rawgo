package ellipsoid

import (
	"testing"
)

func TestCertifyEllipsoidFeasibilityPresets(t *testing.T) {
	optRep, err := CertifyEllipsoidFeasibility(PresetEllipsoidSpec("certified_ellipsoid_deep_cut_feasible", "host-opt"))
	if err != nil {
		t.Fatalf("CertifyEllipsoidFeasibility optimal failed: %v", err)
	}
	if optRep.Verdict != "CERTIFIED_ELLIPSOID_FEASIBLE_INTERIOR" || !optRep.GateSafe {
		t.Fatalf("expected CERTIFIED_ELLIPSOID_FEASIBLE_INTERIOR, got %+v", optRep)
	}
	if !optRep.FeasibleInteriorFound || !optRep.KhachiyanVolumeDecayVerified || optRep.ChebyshevSafetyRadius < optRep.WarnSafetyRadius {
		t.Fatalf("expected interior ball and Khachiyan decay, got %+v", optRep)
	}

	warnRep, err := CertifyEllipsoidFeasibility(PresetEllipsoidSpec("thin_polytope_razor_margin_warn", "host-warn"))
	if err != nil {
		t.Fatalf("CertifyEllipsoidFeasibility warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_ELLIPSOID_THIN_SLAB_MARGIN" || !warnRep.GateSafe || !warnRep.FeasibleInteriorFound {
		t.Fatalf("expected WARN_ELLIPSOID_THIN_SLAB_MARGIN, got %+v", warnRep)
	}

	brkRep, err := CertifyEllipsoidFeasibility(PresetEllipsoidSpec("empty_polytope_deep_cut_infeasible_breach", "host-breach"))
	if err != nil {
		t.Fatalf("CertifyEllipsoidFeasibility breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_ELLIPSOID_EMPTY_POLYTOPE" || brkRep.GateSafe || brkRep.FeasibleInteriorFound {
		t.Fatalf("expected VIOLATED_ELLIPSOID_EMPTY_POLYTOPE, got %+v", brkRep)
	}
}
