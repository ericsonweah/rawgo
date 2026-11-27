package steinvariational

import (
	"encoding/json"
	"testing"
)

func TestSteinVariationalSVGDAllRegimes(t *testing.T) {
	repCert, err := RunSteinVariationalPosterior(PresetSteinVariationalSpec("certified_bimodal_svgd_posterior_safe", "test-svgd-cert"))
	if err != nil {
		t.Fatalf("certified RunSteinVariationalPosterior failed: %v", err)
	}
	if repCert.Verdict != "CERTIFIED_SVGD_POSTERIOR_CONVERGED_SAFE" || !repCert.GateStable {
		t.Fatalf("expected CERTIFIED_SVGD_POSTERIOR_CONVERGED_SAFE, got %s (%s)", repCert.Verdict, repCert.Diagnostic)
	}
	if !repCert.SteinDiscrepancyConverged || !repCert.MultimodalSupportCaptured {
		t.Fatalf("expected KSD convergence and multimodal capture: %+v", repCert)
	}

	repWarn, err := RunSteinVariationalPosterior(PresetSteinVariationalSpec("heavy_secondary_spike_mode_graze_warn", "test-svgd-warn"))
	if err != nil {
		t.Fatalf("warn RunSteinVariationalPosterior failed: %v", err)
	}
	if repWarn.Verdict != "WARN_BIMODAL_TAIL_POSTERIOR_NEAR_CAP" || !repWarn.GateStable {
		t.Fatalf("expected WARN_BIMODAL_TAIL_POSTERIOR_NEAR_CAP, got %s (%s)", repWarn.Verdict, repWarn.Diagnostic)
	}

	repBad, err := RunSteinVariationalPosterior(PresetSteinVariationalSpec("contagion_mode_budget_breach", "test-svgd-bad"))
	if err != nil {
		t.Fatalf("breach RunSteinVariationalPosterior failed: %v", err)
	}
	if repBad.Verdict != "VIOLATED_SVGD_POSTERIOR_BUDGET_BREACH" || repBad.GateStable {
		t.Fatalf("expected VIOLATED_SVGD_POSTERIOR_BUDGET_BREACH & !GateStable, got %s (%s)", repBad.Verdict, repBad.Diagnostic)
	}

	for _, rep := range []*SteinVariationalReport{repCert, repWarn, repBad} {
		if _, jErr := json.Marshal(rep); jErr != nil {
			t.Fatalf("json.Marshal failed for %s: %v", rep.Preset, jErr)
		}
	}
}
