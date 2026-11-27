package roughpath

import "testing"

func TestVerifyRoughPathSignaturePresets(t *testing.T) {
	t.Run("StationaryReparameterizedInvariant", func(t *testing.T) {
		rep, err := VerifyRoughPathSignature(PresetSignatureSpec("stationary_reparameterized_baseline", "prod-stream", 0))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != VerdictCertifiedStationary || !rep.GateHealthy {
			t.Fatalf("expected CERTIFIED_SIGNATURE_STATIONARY_STREAM, got %s (dist=%.5f, levy=%.5f)",
				rep.Verdict, rep.LogSignatureL2Distance, rep.MaxLevyAreaDrift)
		}
		if rep.TimeWarpInvarianceResid > 1e-10 {
			t.Fatalf("expected machine-precision piecewise-linear reparameterization invariance, got %.12e", rep.TimeWarpInvarianceResid)
		}
	})

	t.Run("LevyAreaLeadLagDriftWarning", func(t *testing.T) {
		rep, err := VerifyRoughPathSignature(PresetSignatureSpec("lead_lag_levy_area_inversion", "prod-levy", 0))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != VerdictWarnLevyLeadLagDrift || rep.GateHealthy {
			t.Fatalf("expected WARN_LEVY_AREA_LEAD_LAG_DRIFT, got %s (dist=%.5f, levy=%.5f)",
				rep.Verdict, rep.LogSignatureL2Distance, rep.MaxLevyAreaDrift)
		}
	})

	t.Run("CascadingTensorRegimeBreak", func(t *testing.T) {
		rep, err := VerifyRoughPathSignature(PresetSignatureSpec("cascading_tensor_regime_break", "prod-break", 0))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != VerdictAlertRegimeBreak || rep.GateHealthy {
			t.Fatalf("expected ALERT_SIGNATURE_TENSOR_REGIME_BREAK, got %s (dist=%.5f)",
				rep.Verdict, rep.LogSignatureL2Distance)
		}
	})
}
