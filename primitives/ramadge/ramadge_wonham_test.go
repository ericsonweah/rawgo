package ramadge

import "testing"

func TestSynthesizeSupremalSupervisorPresets(t *testing.T) {
	cert, err := SynthesizeSupremalSupervisor(PresetPlantSpec("certified_controllable_canary_supervisor", "test-cert"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if cert.Verdict != VerdictCertifiedSupremalSupervisor || !cert.GateAllowed {
		t.Fatalf("expected %s allowed, got %s (diag=%s)", VerdictCertifiedSupremalSupervisor, cert.Verdict, cert.Diagnostic)
	}
	if cert.SupremalSafeStatesCount != 4 || cert.DisabledControllableCnt != 1 || cert.BlockingTrimmedCount != 0 {
		t.Fatalf("unexpected counts: safe=%d disabled=%d trimmed=%d",
			cert.SupremalSafeStatesCount, cert.DisabledControllableCnt, cert.BlockingTrimmedCount)
	}
	if !cert.ControllableVerified || !cert.NonblockingVerified || !cert.InitialStateSurvives {
		t.Fatalf("expected controllable + nonblocking + initial state survival")
	}

	trimRep, err := SynthesizeSupremalSupervisor(PresetPlantSpec("nonblocking_trim_restricted_supervisor", "test-trim"))
	if err != nil {
		t.Fatalf("trim preset failed: %v", err)
	}
	if trimRep.Verdict != VerdictWarnRestrictedTrim || !trimRep.GateAllowed {
		t.Fatalf("expected %s allowed, got %s (diag=%s)", VerdictWarnRestrictedTrim, trimRep.Verdict, trimRep.Diagnostic)
	}
	if trimRep.BlockingTrimmedCount < 2 || trimRep.DisabledControllableCnt < 2 {
		t.Fatalf("expected >=2 blocking trimmed and >=2 disabled controllable transitions, got trim=%d dis=%d",
			trimRep.BlockingTrimmedCount, trimRep.DisabledControllableCnt)
	}

	blk, err := SynthesizeSupremalSupervisor(PresetPlantSpec("uncontrollable_cascade_unpreventable", "test-blk"))
	if err != nil {
		t.Fatalf("blocked preset failed: %v", err)
	}
	if blk.Verdict != VerdictBlockedUncontrollableReach || blk.GateAllowed || blk.InitialStateSurvives {
		t.Fatalf("expected %s blocked with empty initial state, got verdict=%s gate=%v init=%v",
			VerdictBlockedUncontrollableReach, blk.Verdict, blk.GateAllowed, blk.InitialStateSurvives)
	}
	if blk.WitnessCascadePath == "" {
		t.Fatalf("expected non-empty uncontrollable cascade witness path")
	}
}
