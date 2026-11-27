package cegar

import "testing"

func TestVerifyCEGARModelPresets(t *testing.T) {
	cSpec := PresetCEGARSpec("certified_fenced_epoch_cegar_inductive", "prod-rbac-cegar")
	cRep, err := VerifyCEGARModel(cSpec)
	if err != nil {
		t.Fatalf("certified cegar failed: %v", err)
	}
	if !cRep.GateSafe || !cRep.InductiveSafetyProved || cRep.Verdict != VerdictCertifiedCEGARInductive {
		t.Fatalf("expected %s, got %s (%s)", VerdictCertifiedCEGARInductive, cRep.Verdict, cRep.Diagnostic)
	}
	if cRep.SpuriousTracesEliminated < 1 || !cRep.InterpolantsSoundVerified {
		t.Fatalf("expected >=1 sound Craig interpolant refinement: %+v", cRep)
	}

	wSpec := PresetCEGARSpec("deep_refinement_slow_convergence_warn", "deep-rbac-cegar")
	wRep, err := VerifyCEGARModel(wSpec)
	if err != nil {
		t.Fatalf("deep cegar failed: %v", err)
	}
	if !wRep.GateSafe || !wRep.InductiveSafetyProved || wRep.Verdict != VerdictWarnHighRefinementDepth {
		t.Fatalf("expected %s, got %s (spurious=%d, rounds=%d, diag=%s)",
			VerdictWarnHighRefinementDepth, wRep.Verdict, wRep.SpuriousTracesEliminated, wRep.RefinementRoundsUsed, wRep.Diagnostic)
	}

	vSpec := PresetCEGARSpec("real_privilege_escalation_counterexample", "buggy-rbac-cegar")
	vRep, err := VerifyCEGARModel(vSpec)
	if err != nil {
		t.Fatalf("violated cegar failed: %v", err)
	}
	if vRep.GateSafe || vRep.InductiveSafetyProved || vRep.Verdict != VerdictViolatedConcreteTrace {
		t.Fatalf("expected %s, got %s (%s)", VerdictViolatedConcreteTrace, vRep.Verdict, vRep.Diagnostic)
	}
	if len(vRep.ConcreteCounterexampleTrace) < 2 {
		t.Fatalf("expected concrete counterexample trace, got %v", vRep.ConcreteCounterexampleTrace)
	}
}
