package floydcycle

import "testing"

func TestCertifyFloydCyclePresets(t *testing.T) {
	okRep, err := CertifyFloydCycle(PresetFloydCycleSpec("certified_brent_floyd_steady_heartbeat_orbit", "prod-fsm"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if okRep.Verdict != "CERTIFIED_BRENT_FLOYD_STEADY_ORBIT_EXACT" || !okRep.GateFloydCycleSafe || !okRep.BrentFloydAgreementOK || !okRep.RhoIdentityVerified {
		t.Fatalf("expected CERTIFIED_BRENT_FLOYD_STEADY_ORBIT_EXACT, got %+v", okRep)
	}
	if okRep.TransientTailMu != 4 || okRep.CyclePeriodLambda != 4 || okRep.CycleEntryState != "hb-leader" || okRep.BrentTransitionEvals >= okRep.FloydTransitionEvals {
		t.Fatalf("expected mu=4, lambda=4, entry=hb-leader, Brent<Floyd evals, got %+v", okRep)
	}

	warnRep, err := CertifyFloydCycle(PresetFloydCycleSpec("long_transient_warmup_orbit_near_cap_warn", "warn-fsm"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warnRep.Verdict != "WARN_EXTENDED_TRANSIENT_TAIL_NEAR_CAP" || !warnRep.GateFloydCycleSafe || warnRep.TransientTailMu != 7 {
		t.Fatalf("expected WARN_EXTENDED_TRANSIENT_TAIL_NEAR_CAP with mu=7, got %+v", warnRep)
	}

	brkRep, err := CertifyFloydCycle(PresetFloydCycleSpec("unauthorized_flap_livelock_cycle_breach", "breach-fsm"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if brkRep.Verdict != "VIOLATED_LIVELOCK_CYCLE_OR_PERIOD_BREACH" || brkRep.GateFloydCycleSafe || !brkRep.ContainsLivelockState || brkRep.CyclePeriodLambda != 9 {
		t.Fatalf("expected VIOLATED_LIVELOCK_CYCLE_OR_PERIOD_BREACH with lambda=9, got %+v", brkRep)
	}
}
