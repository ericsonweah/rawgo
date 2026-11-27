package grahamscan

import "testing"

func TestCertifyGrahamScanHullPresets(t *testing.T) {
	okSpec := PresetGrahamScanSpec("certified_graham_hull_pareto_envelope_safe", "test-grs-ok")
	okRep, err := CertifyGrahamScanHull(okSpec)
	if err != nil {
		t.Fatalf("CertifyGrahamScanHull optimal failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_GRAHAM_HULL_PARETO_FRONTIER_SAFE" || !okRep.GateGrahamHullSafe {
		t.Fatalf("expected CERTIFIED_GRAHAM_HULL_PARETO_FRONTIER_SAFE, got %+v", okRep)
	}
	if !okRep.StrictCCWHullVerified || !okRep.AllPointsContainedVerified || okRep.HullVerticesCount != 7 || okRep.SLACompliantParetoCount != 3 {
		t.Fatalf("unexpected hull/Pareto geometry: %+v", okRep)
	}

	warnSpec := PresetGrahamScanSpec("collinear_boundary_tight_pareto_warn", "test-grs-warn")
	warnRep, err := CertifyGrahamScanHull(warnSpec)
	if err != nil {
		t.Fatalf("CertifyGrahamScanHull warn failed: %v", err)
	}
	if warnRep.Verdict != "WARN_COLLINEAR_BOUNDARY_OR_PARETO_TIGHT" || !warnRep.GateGrahamHullSafe || warnRep.CollinearPrunedCount < 2 {
		t.Fatalf("expected WARN_COLLINEAR_BOUNDARY_OR_PARETO_TIGHT with collinear pruning, got %+v", warnRep)
	}

	brkSpec := PresetGrahamScanSpec("degenerate_collinear_or_sla_envelope_breach", "test-grs-breach")
	brkRep, err := CertifyGrahamScanHull(brkSpec)
	if err != nil {
		t.Fatalf("CertifyGrahamScanHull breach failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_DEGENERATE_HULL_OR_SLA_ENVELOPE_BREACH" || brkRep.GateGrahamHullSafe || brkRep.ShoelaceHullArea != 0 {
		t.Fatalf("expected VIOLATED_DEGENERATE_HULL_OR_SLA_ENVELOPE_BREACH, got %+v", brkRep)
	}
}
