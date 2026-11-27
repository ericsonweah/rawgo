package mirrorprox

import "testing"

func TestSolveMirrorProxSaddlePresets(t *testing.T) {
	cSpec := PresetMirrorProxSpec("certified_kl_simplex_minimax_equilibrium", "prod-kl-mesh")
	cRep, err := SolveMirrorProxSaddle(cSpec)
	if err != nil {
		t.Fatalf("certified mirrorprox failed: %v", err)
	}
	if !cRep.GateHealthy || cRep.Verdict != VerdictCertifiedMirrorProxSaddle {
		t.Fatalf("expected %s, got %s (%s)", VerdictCertifiedMirrorProxSaddle, cRep.Verdict, cRep.Diagnostic)
	}
	if !cRep.NemirovskiBoundSatisfied || !cRep.SimplexConservationValid || cRep.MinimaxGainMS <= 10.0 {
		t.Fatalf("expected Nemirovski O(1/T) bound, simplex conservation, and >10ms minimax gain: %+v", cRep)
	}

	wSpec := PresetMirrorProxSpec("high_skew_slow_duality_gap_graze", "graze-kl-mesh")
	wRep, err := SolveMirrorProxSaddle(wSpec)
	if err != nil {
		t.Fatalf("graze mirrorprox failed: %v", err)
	}
	if !wRep.GateHealthy || wRep.Verdict != VerdictWarnAsymmetricSaddleGraze {
		t.Fatalf("expected %s, got %s (worst=%.2fms)", VerdictWarnAsymmetricSaddleGraze, wRep.Verdict, wRep.PrimalWorstCaseMS)
	}

	bSpec := PresetMirrorProxSpec("jammed_cutset_minimax_sla_breach", "jammed-kl-mesh")
	bRep, err := SolveMirrorProxSaddle(bSpec)
	if err != nil {
		t.Fatalf("breach mirrorprox failed: %v", err)
	}
	if bRep.GateHealthy || bRep.Verdict != VerdictViolatedMinimaxSLABreach {
		t.Fatalf("expected %s, got %s (worst=%.2fms)", VerdictViolatedMinimaxSLABreach, bRep.Verdict, bRep.PrimalWorstCaseMS)
	}
}
