package convexhull

import (
	"encoding/json"
	"testing"
)

func TestConvexHullQuickhullAllRegimes(t *testing.T) {
	repCert, err := AnalyzeConvexHull(PresetConvexHullSpec("certified_interior_pareto_hull_envelope", "test-cvh-cert"))
	if err != nil {
		t.Fatalf("certified AnalyzeConvexHull failed: %v", err)
	}
	if repCert.Verdict != "CERTIFIED_TELEMETRY_INSIDE_CONVEX_HULL" || !repCert.GateHealthy {
		t.Fatalf("expected CERTIFIED_TELEMETRY_INSIDE_CONVEX_HULL, got %s (%s)", repCert.Verdict, repCert.Diagnostic)
	}
	if !repCert.EulerManifoldVerified || repCert.EulerCharacteristic != 2 || !repCert.AllBaselineEnclosed {
		t.Fatalf("expected Euler V-E+F=2 & baseline containment: %+v", repCert)
	}

	repWarn, err := AnalyzeConvexHull(PresetConvexHullSpec("facet_skin_boundary_graze_warning", "test-cvh-warn"))
	if err != nil {
		t.Fatalf("warn AnalyzeConvexHull failed: %v", err)
	}
	if repWarn.Verdict != "WARN_FACET_BOUNDARY_SKIN_PROXIMITY" || !repWarn.GateHealthy {
		t.Fatalf("expected WARN_FACET_BOUNDARY_SKIN_PROXIMITY, got %s (%s)", repWarn.Verdict, repWarn.Diagnostic)
	}

	repBad, err := AnalyzeConvexHull(PresetConvexHullSpec("correlated_excursion_outside_facet_breach", "test-cvh-bad"))
	if err != nil {
		t.Fatalf("excursion AnalyzeConvexHull failed: %v", err)
	}
	if repBad.Verdict != "VIOLATED_OUT_OF_HULL_REGIME_EXCURSION" || repBad.GateHealthy || !repBad.CorrelatedExcursionCaught {
		t.Fatalf("expected VIOLATED_OUT_OF_HULL_REGIME_EXCURSION & CorrelatedExcursionCaught=true, got %+v", repBad)
	}

	for _, rep := range []*ConvexHullReport{repCert, repWarn, repBad} {
		if _, jErr := json.Marshal(rep); jErr != nil {
			t.Fatalf("json.Marshal failed for %s: %v", rep.Preset, jErr)
		}
	}
}
