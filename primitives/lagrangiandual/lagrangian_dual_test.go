package lagrangiandual

import (
	"encoding/json"
	"testing"
)

func TestLagrangianDualAllRegimes(t *testing.T) {
	repCert, err := SolveLagrangianDual(PresetLagrangianDualSpec("certified_lagrangian_zero_gap_coupled", "test-lgd-cert"))
	if err != nil {
		t.Fatalf("certified SolveLagrangianDual failed: %v", err)
	}
	if repCert.Verdict != "CERTIFIED_LAGRANGIAN_STRONG_DUALITY_OPTIMAL" || !repCert.GateFeasible {
		t.Fatalf("expected CERTIFIED_LAGRANGIAN_STRONG_DUALITY_OPTIMAL, got %s (%s)", repCert.Verdict, repCert.Diagnostic)
	}
	if !repCert.ZeroDualityGapVerified || !repCert.ComplementarySlacknessVerified {
		t.Fatalf("expected zero duality gap and complementary slackness: %+v", repCert)
	}

	repWarn, err := SolveLagrangianDual(PresetLagrangianDualSpec("binding_shadow_price_trunk_saturation_warn", "test-lgd-warn"))
	if err != nil {
		t.Fatalf("warn SolveLagrangianDual failed: %v", err)
	}
	if repWarn.Verdict != "WARN_SHADOW_PRICE_TRUNK_CONGESTION_HIGH" || !repWarn.GateFeasible {
		t.Fatalf("expected WARN_SHADOW_PRICE_TRUNK_CONGESTION_HIGH, got %s (%s)", repWarn.Verdict, repWarn.Diagnostic)
	}

	repBad, err := SolveLagrangianDual(PresetLagrangianDualSpec("infeasible_coupled_trunk_quota_breach", "test-lgd-bad"))
	if err != nil {
		t.Fatalf("breach SolveLagrangianDual failed: %v", err)
	}
	if repBad.Verdict != "VIOLATED_LAGRANGIAN_COUPLED_CAP_BREACH" || repBad.GateFeasible {
		t.Fatalf("expected VIOLATED_LAGRANGIAN_COUPLED_CAP_BREACH & !GateFeasible, got %s (%s)", repBad.Verdict, repBad.Diagnostic)
	}

	for _, rep := range []*LagrangianDualReport{repCert, repWarn, repBad} {
		if _, jErr := json.Marshal(rep); jErr != nil {
			t.Fatalf("json.Marshal failed for %s: %v", rep.Preset, jErr)
		}
	}
}
