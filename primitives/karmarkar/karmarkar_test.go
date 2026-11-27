package karmarkar

import "testing"

func TestKarmarkarPresetsAndCentralPathInvariants(t *testing.T) {
	okRep, err := AllocateKarmarkarBarrier(PresetKarmarkarSpec("certified_karmarkar_central_path_optimal", "test-kmk-ok"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_CENTRAL_PATH_ZERO_GAP" || !okRep.GateCentralSafe || !okRep.ZeroDualityGapVerified || !okRep.StrictInteriorFound {
		t.Fatalf("unexpected certified report: %+v", okRep)
	}

	warnRep, err := AllocateKarmarkarBarrier(PresetKarmarkarSpec("tight_barrier_boundary_graze_warn", "test-kmk-warn"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_BARRIER_SLACK_NEAR_BOUNDARY" || !warnRep.GateCentralSafe || !warnRep.ZeroDualityGapVerified {
		t.Fatalf("unexpected warn report: %+v", warnRep)
	}

	brkRep, err := AllocateKarmarkarBarrier(PresetKarmarkarSpec("infeasible_quota_central_path_breach", "test-kmk-brk"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_PRIMAL_DUAL_INFEASIBLE" || brkRep.GateCentralSafe || !brkRep.PrimalInfeasibleCertified {
		t.Fatalf("unexpected breach report: %+v", brkRep)
	}
}
