package absinterp

import "testing"

func TestVerifyAutoscalerAndRateLimiterGuardrails(t *testing.T) {
	okRep, err := VerifyAutoscalerAndRateLimiterGuardrails(GuardrailVerifierSpec{
		PolicyName:  "prod-pid-autoscaler-v23",
		Preset:      "clamped_hysteresis_autoscaler",
		MinReplicas: 2,
		MaxReplicas: 16,
	})
	if err != nil {
		t.Fatalf("clamped_hysteresis_autoscaler failed: %v", err)
	}
	if !okRep.GatePassed || okRep.Verdict != "PROVEN_BOUNDED_STABLE" || okRep.SafetyScorePct != 100 || !okRep.ConservationProven {
		t.Fatalf("expected PROVEN_BOUNDED_STABLE 100%%, got %+v", okRep)
	}

	divRep, err := VerifyAutoscalerAndRateLimiterGuardrails(GuardrailVerifierSpec{
		PolicyName: "zero-divisor-drill",
		Preset:     "unclamped_zero_divisor_autoscaler",
	})
	if err != nil {
		t.Fatalf("unclamped_zero_divisor_autoscaler failed: %v", err)
	}
	if divRep.GatePassed || divRep.DivisionByZeroSafe || divRep.Verdict != "BLOCKED_DIV_BY_ZERO_AND_UNBOUNDED" {
		t.Fatalf("expected BLOCKED_DIV_BY_ZERO_AND_UNBOUNDED, got %+v", divRep)
	}

	oscRep, err := VerifyAutoscalerAndRateLimiterGuardrails(GuardrailVerifierSpec{
		PolicyName: "bang-bang-gain-drill",
		Preset:     "oscillating_gain_instability",
	})
	if err != nil {
		t.Fatalf("oscillating_gain_instability failed: %v", err)
	}
	if oscRep.GatePassed || oscRep.OscillationFree || oscRep.Verdict != "BLOCKED_OSCILLATION_RISK" {
		t.Fatalf("expected BLOCKED_OSCILLATION_RISK, got %+v", oscRep)
	}
}
