package conformal

import "testing"

func TestVerifyConformalSLAEnvelopePresets(t *testing.T) {
	t.Run("ExchangeableStationaryCalibrated", func(t *testing.T) {
		rep, err := VerifyConformalSLAEnvelope(PresetConformalSpec("exchangeable_stationary_sla_stream", "prod-sla"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != VerdictCertifiedCalibrated || !rep.GateHealthy || rep.EmpiricalCoveragePct < 88.0 {
			t.Fatalf("expected CERTIFIED_CONFORMAL_COVERAGE_CALIBRATED, got %s (cov=%.1f%%, alpha=%.3f)",
				rep.Verdict, rep.EmpiricalCoveragePct, rep.FinalAdaptedAlpha)
		}
	})

	t.Run("GradualDriftACIAdapting", func(t *testing.T) {
		rep, err := VerifyConformalSLAEnvelope(PresetConformalSpec("gradual_covariate_drift_aci_adapting", "prod-drift"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != VerdictWarnACIDriftAdapt || rep.GateHealthy {
			t.Fatalf("expected WARN_ACI_ALPHA_DRIFT_ADAPTING, got %s (cov=%.1f%%, alpha=%.3f, q=%.1f->%.1f)",
				rep.Verdict, rep.EmpiricalCoveragePct, rep.FinalAdaptedAlpha, rep.InitialSplitQuantMS, rep.FinalAdaptedQuantMS)
		}
	})

	t.Run("AbruptRegimeCollapseAlert", func(t *testing.T) {
		rep, err := VerifyConformalSLAEnvelope(PresetConformalSpec("abrupt_adversarial_regime_collapse", "prod-collapse"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rep.Verdict != VerdictAlertCoverageBreak || rep.GateHealthy {
			t.Fatalf("expected ALERT_EXCHANGEABILITY_COVERAGE_COLLAPSE, got %s (cov=%.1f%%)", rep.Verdict, rep.EmpiricalCoveragePct)
		}
	})
}
