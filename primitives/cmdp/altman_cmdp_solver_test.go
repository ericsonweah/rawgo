package cmdp

import "testing"

func TestSolveCMDPControllerPresets(t *testing.T) {
	cSpec := PresetCMDPSpec("certified_slater_interior_cmdp_policy", "prod-cmdp")
	cRep, err := SolveCMDPController(cSpec)
	if err != nil {
		t.Fatalf("certified cmdp failed: %v", err)
	}
	if !cRep.GateSafe || cRep.Verdict != VerdictCertifiedCMDPSaddleSafe {
		t.Fatalf("expected %s, got %s (%s)", VerdictCertifiedCMDPSaddleSafe, cRep.Verdict, cRep.Diagnostic)
	}
	if !cRep.PrimalFeasible || !cRep.StrongDualityVerified || !cRep.AltmanTheoremVerified {
		t.Fatalf("expected PrimalFeasible, StrongDuality, and Altman theorem verified: %+v", cRep)
	}

	wSpec := PresetCMDPSpec("tight_dual_shadow_randomized_boundary", "tight-cmdp")
	wRep, err := SolveCMDPController(wSpec)
	if err != nil {
		t.Fatalf("warn cmdp failed: %v", err)
	}
	if !wRep.GateSafe || wRep.Verdict != VerdictWarnTightSlaterMixing {
		t.Fatalf("expected %s, got %s (%s)", VerdictWarnTightSlaterMixing, wRep.Verdict, wRep.Diagnostic)
	}
	if wRep.RandomizedStatesCount < 1 || wRep.RandomizedStatesCount > 2 {
		t.Fatalf("expected 1..2 randomized states by Altman theorem, got %d", wRep.RandomizedStatesCount)
	}

	iSpec := PresetCMDPSpec("infeasible_slater_violation_cmdp_reject", "infeasible-cmdp")
	iRep, err := SolveCMDPController(iSpec)
	if err != nil {
		t.Fatalf("infeasible cmdp failed: %v", err)
	}
	if iRep.GateSafe || iRep.PrimalFeasible || iRep.Verdict != VerdictInfeasibleCMDPConflict {
		t.Fatalf("expected %s, got %s (%s)", VerdictInfeasibleCMDPConflict, iRep.Verdict, iRep.Diagnostic)
	}
}
