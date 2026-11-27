package zonotope

import (
	"encoding/json"
	"testing"
)

func TestVerifyZonotopeReachabilityPresets(t *testing.T) {
	safeRep, err := VerifyZonotopeReachability(PresetZonotopeSpec("certified_damped_host_zonotope_tube", "zono-safe"))
	if err != nil {
		t.Fatalf("safe preset failed: %v", err)
	}
	if safeRep.Verdict != VerdictCertifiedZonotopeSafe || !safeRep.GateSafe || !safeRep.OuterInclusionSound {
		t.Fatalf("expected %s safe, got %s (margin=%.4f diag=%s)",
			VerdictCertifiedZonotopeSafe, safeRep.Verdict, safeRep.MinSafetyMargin, safeRep.Diagnostic)
	}
	if _, jErr := json.Marshal(safeRep); jErr != nil {
		t.Fatalf("json.Marshal(safeRep): %v", jErr)
	}

	grazeRep, err := VerifyZonotopeReachability(PresetZonotopeSpec("girard_order_reduction_boundary_graze", "zono-graze"))
	if err != nil {
		t.Fatalf("graze preset failed: %v", err)
	}
	if grazeRep.Verdict != VerdictWarnGirardGraze || !grazeRep.GateSafe || grazeRep.TotalReductionsApplied == 0 {
		t.Fatalf("expected %s warn-safe with Girard reductions, got %s (margin=%.4f red=%d diag=%s)",
			VerdictWarnGirardGraze, grazeRep.Verdict, grazeRep.MinSafetyMargin, grazeRep.TotalReductionsApplied, grazeRep.Diagnostic)
	}
	if _, jErr := json.Marshal(grazeRep); jErr != nil {
		t.Fatalf("json.Marshal(grazeRep): %v", jErr)
	}

	violRep, err := VerifyZonotopeReachability(PresetZonotopeSpec("unclamped_burst_hyperplane_breach", "zono-viol"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if violRep.Verdict != VerdictViolatedHyperplane || violRep.GateSafe || violRep.AllGuardsSatisfied {
		t.Fatalf("expected %s rejected, got %s (margin=%.4f diag=%s)",
			VerdictViolatedHyperplane, violRep.Verdict, violRep.MinSafetyMargin, violRep.Diagnostic)
	}
	if _, jErr := json.Marshal(violRep); jErr != nil {
		t.Fatalf("json.Marshal(violRep): %v", jErr)
	}
}
