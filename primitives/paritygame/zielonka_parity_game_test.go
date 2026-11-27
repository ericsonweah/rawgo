package paritygame

import "testing"

func TestParityGameZielonkaAllRegimes(t *testing.T) {
	repCert, err := SynthesizeParityController(PresetParityGameSpec("certified_omega_liveness_winning_controller", "test-pg-cert"))
	if err != nil {
		t.Fatalf("certified SynthesizeParityController failed: %v", err)
	}
	if repCert.Verdict != "CERTIFIED_PARITY_WINNING_STRATEGY" || !repCert.GateSafe {
		t.Fatalf("expected CERTIFIED_PARITY_WINNING_STRATEGY, got %s (%s)", repCert.Verdict, repCert.Diagnostic)
	}
	if !repCert.InitialStateWonByController || !repCert.PositionalTrapVerified || !repCert.AllInducedCyclesParityValid {
		t.Fatalf("expected positional trap & cycle parity proofs to hold: %+v", repCert)
	}

	repWarn, err := SynthesizeParityController(PresetParityGameSpec("deep_alternation_recovery_loop_warn", "test-pg-warn"))
	if err != nil {
		t.Fatalf("warn SynthesizeParityController failed: %v", err)
	}
	if repWarn.Verdict != "WARN_HIGH_ALTERNATION_RECOVERY_LATENCY" || !repWarn.GateSafe {
		t.Fatalf("expected WARN_HIGH_ALTERNATION_RECOVERY_LATENCY, got %s (%s)", repWarn.Verdict, repWarn.Diagnostic)
	}
	if !repWarn.PositionalTrapVerified || !repWarn.AllInducedCyclesParityValid || len(repWarn.WinningRegionW1) == 0 {
		t.Fatalf("expected sound partition with non-empty peripheral W1: %+v", repWarn)
	}

	repBad, err := SynthesizeParityController(PresetParityGameSpec("unrealizable_liveness_starvation_env_wins", "test-pg-bad"))
	if err != nil {
		t.Fatalf("unrealizable SynthesizeParityController failed: %v", err)
	}
	if repBad.Verdict != "VIOLATED_ENV_ODD_CYCLE_WINNING_TRAP" || repBad.GateSafe {
		t.Fatalf("expected VIOLATED_ENV_ODD_CYCLE_WINNING_TRAP & !GateSafe, got %s", repBad.Verdict)
	}
	if repBad.InitialStateWonByController || !repBad.PositionalTrapVerified || !repBad.AllInducedCyclesParityValid {
		t.Fatalf("expected Player 1 to win initial state with valid odd-cycle trap: %+v", repBad)
	}
}
