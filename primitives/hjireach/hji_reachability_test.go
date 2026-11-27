package hjireach

import "testing"

func TestVerifyHostHJIReachabilityPresets(t *testing.T) {
	t.Run("CertifiedBackwardSafeTube", func(t *testing.T) {
		rep, err := VerifyHostHJIReachability(PresetHostHJISpec("certified_backward_safe_canary", "prod-safe-hji", 0))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != VerdictCertifiedSafeTube || !rep.GateAllowed {
			t.Fatalf("expected CERTIFIED_HJI_BACKWARD_SAFE_TUBE, got %s (V0=%.4f, diag=%s)", rep.Verdict, rep.BackwardTubeValueV0, rep.Diagnostic)
		}
		if rep.BackwardTubeValueV0 < 0.08 || rep.CFLNumber > 0.85 {
			t.Fatalf("expected V0>=0.08 and CFL<=0.85, got V0=%.4f CFL=%.4f", rep.BackwardTubeValueV0, rep.CFLNumber)
		}
	})

	t.Run("DegradedSaddleMargin", func(t *testing.T) {
		rep, err := VerifyHostHJIReachability(PresetHostHJISpec("boundary_saddle_marginal_canary", "prod-saddle-hji", 0))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != VerdictDegradedSaddleMargin || !rep.GateAllowed {
			t.Fatalf("expected DEGRADED_BOUNDARY_SADDLE_MARGIN, got %s (V0=%.4f)", rep.Verdict, rep.BackwardTubeValueV0)
		}
	})

	t.Run("UnavoidableReachViolationBlocked", func(t *testing.T) {
		rep, err := VerifyHostHJIReachability(PresetHostHJISpec("unavoidable_adversarial_reach_breach", "prod-breach-hji", 0))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != VerdictBlockedReachViolation || rep.GateAllowed {
			t.Fatalf("expected BLOCKED_UNAVOIDABLE_REACH_VIOLATION, got %s (V0=%.4f)", rep.Verdict, rep.BackwardTubeValueV0)
		}
		if rep.BackwardTubeValueV0 >= 0 {
			t.Fatalf("expected negative V0 inside BRT, got %.4f", rep.BackwardTubeValueV0)
		}
	})
}
