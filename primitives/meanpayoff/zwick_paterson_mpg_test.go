package meanpayoff

import (
	"encoding/json"
	"testing"
)

func TestMeanPayoffZwickPatersonAllRegimes(t *testing.T) {
	repCert, err := SynthesizeMeanPayoff(PresetMeanPayoffSpec("certified_zwick_paterson_throughput_floor", "test-mpg-cert"))
	if err != nil {
		t.Fatalf("certified SynthesizeMeanPayoff failed: %v", err)
	}
	if repCert.Verdict != "CERTIFIED_MEAN_PAYOFF_FLOOR_GUARANTEED" || !repCert.GateSafe {
		t.Fatalf("expected CERTIFIED_MEAN_PAYOFF_FLOOR_GUARANTEED, got %s (%s)", repCert.Verdict, repCert.Diagnostic)
	}
	if !repCert.ZwickPatersonExactVerified || !repCert.PositionalSaddleVerified {
		t.Fatalf("expected exact Zwick-Paterson & positional saddle proofs: %+v", repCert)
	}

	repWarn, err := SynthesizeMeanPayoff(PresetMeanPayoffSpec("tight_adversarial_jitter_margin_warn", "test-mpg-warn"))
	if err != nil {
		t.Fatalf("warn SynthesizeMeanPayoff failed: %v", err)
	}
	if repWarn.Verdict != "WARN_ADVERSARIAL_JITTER_MARGIN_TIGHT" || !repWarn.GateSafe {
		t.Fatalf("expected WARN_ADVERSARIAL_JITTER_MARGIN_TIGHT, got %s (%s)", repWarn.Verdict, repWarn.Diagnostic)
	}

	repBad, err := SynthesizeMeanPayoff(PresetMeanPayoffSpec("violated_brownout_cycle_sla_starvation", "test-mpg-bad"))
	if err != nil {
		t.Fatalf("violated SynthesizeMeanPayoff failed: %v", err)
	}
	if repBad.Verdict != "VIOLATED_MEAN_PAYOFF_SLA_STARVATION" || repBad.GateSafe {
		t.Fatalf("expected VIOLATED_MEAN_PAYOFF_SLA_STARVATION & !GateSafe, got %s (%s)", repBad.Verdict, repBad.Diagnostic)
	}

	for _, rep := range []*MeanPayoffReport{repCert, repWarn, repBad} {
		if _, jErr := json.Marshal(rep); jErr != nil {
			t.Fatalf("json.Marshal failed for %s: %v", rep.Preset, jErr)
		}
	}
}
