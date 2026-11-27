package blackwell

import (
	"encoding/json"
	"testing"
)

func TestBlackwellApproachabilityAllRegimes(t *testing.T) {
	repCert, err := SteerBlackwellPolytope(PresetBlackwellSpec("certified_blackwell_polytope_interior", "test-bkw-cert"))
	if err != nil {
		t.Fatalf("certified SteerBlackwellPolytope failed: %v", err)
	}
	if repCert.Verdict != "CERTIFIED_BLACKWELL_APPROACHABILITY_CONVERGED" || !repCert.GateStable {
		t.Fatalf("expected CERTIFIED_BLACKWELL_APPROACHABILITY_CONVERGED, got %s (%s)", repCert.Verdict, repCert.Diagnostic)
	}
	if !repCert.HalfspaceApproachable || !repCert.BlackwellRateBoundVerified {
		t.Fatalf("expected halfspace approachable & Blackwell O(1/sqrt(T)) bound verified: %+v", repCert)
	}

	repWarn, err := SteerBlackwellPolytope(PresetBlackwellSpec("tight_polytope_boundary_graze_warn", "test-bkw-warn"))
	if err != nil {
		t.Fatalf("warn SteerBlackwellPolytope failed: %v", err)
	}
	if repWarn.Verdict != "WARN_ADVERSARIAL_POLYTOPE_BOUNDARY_GRAZE" || !repWarn.GateStable {
		t.Fatalf("expected WARN_ADVERSARIAL_POLYTOPE_BOUNDARY_GRAZE, got %s (%s)", repWarn.Verdict, repWarn.Diagnostic)
	}

	repBad, err := SteerBlackwellPolytope(PresetBlackwellSpec("unapproachable_halfspace_conflict_reject", "test-bkw-bad"))
	if err != nil {
		t.Fatalf("infeasible SteerBlackwellPolytope failed: %v", err)
	}
	if repBad.Verdict != "INFEASIBLE_BLACKWELL_HALFSPACE_UNAPPROACHABLE" || repBad.GateStable {
		t.Fatalf("expected INFEASIBLE_BLACKWELL_HALFSPACE_UNAPPROACHABLE & !GateStable, got %s (%s)", repBad.Verdict, repBad.Diagnostic)
	}

	for _, rep := range []*BlackwellReport{repCert, repWarn, repBad} {
		if _, jErr := json.Marshal(rep); jErr != nil {
			t.Fatalf("json.Marshal failed for %s: %v", rep.Preset, jErr)
		}
	}
}
