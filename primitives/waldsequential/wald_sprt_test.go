package waldsequential

import (
	"encoding/json"
	"testing"
)

func TestWaldSPRTAllRegimes(t *testing.T) {
	repCert, err := EvaluateWaldSPRT(PresetWaldSPRTSpec("certified_clean_canary_early_accept", "test-wld-cert"))
	if err != nil {
		t.Fatalf("certified EvaluateWaldSPRT failed: %v", err)
	}
	if repCert.Verdict != "CERTIFIED_WALD_SPRT_CANARY_PROMOTED" || !repCert.GateHealthy {
		t.Fatalf("expected CERTIFIED_WALD_SPRT_CANARY_PROMOTED, got %s (%s)", repCert.Verdict, repCert.Diagnostic)
	}
	if !repCert.WaldThresholdsVerified || repCert.SampleSavingsPct <= 30.0 {
		t.Fatalf("expected Wald early stopping sample savings > 30%%: %+v", repCert)
	}

	repWarn, err := EvaluateWaldSPRT(PresetWaldSPRTSpec("borderline_drift_continuation_band_warn", "test-wld-warn"))
	if err != nil {
		t.Fatalf("warn EvaluateWaldSPRT failed: %v", err)
	}
	if repWarn.Verdict != "WARN_INCONCLUSIVE_CONTINUATION_REGION_DRIFT" || !repWarn.GateHealthy {
		t.Fatalf("expected WARN_INCONCLUSIVE_CONTINUATION_REGION_DRIFT, got %s (%s)", repWarn.Verdict, repWarn.Diagnostic)
	}

	repBad, err := EvaluateWaldSPRT(PresetWaldSPRTSpec("degraded_canary_sprt_immediate_halt", "test-wld-bad"))
	if err != nil {
		t.Fatalf("breach EvaluateWaldSPRT failed: %v", err)
	}
	if repBad.Verdict != "VIOLATED_WALD_SPRT_DEGRADATION_HALT" || repBad.GateHealthy {
		t.Fatalf("expected VIOLATED_WALD_SPRT_DEGRADATION_HALT & !GateHealthy, got %s (%s)", repBad.Verdict, repBad.Diagnostic)
	}

	for _, rep := range []*WaldSPRTReport{repCert, repWarn, repBad} {
		if _, jErr := json.Marshal(rep); jErr != nil {
			t.Fatalf("json.Marshal failed for %s: %v", rep.Preset, jErr)
		}
	}
}
