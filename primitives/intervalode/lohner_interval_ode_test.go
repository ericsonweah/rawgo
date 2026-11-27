package intervalode

import (
	"encoding/json"
	"testing"
)

func TestIntervalODELohnerAllRegimes(t *testing.T) {
	repCert, err := VerifyIntervalODEFlowpipe(PresetIntervalODESpec("certified_lohner_qr_thermal_safe_tube", "test-ode-cert"))
	if err != nil {
		t.Fatalf("certified VerifyIntervalODEFlowpipe failed: %v", err)
	}
	if repCert.Verdict != "CERTIFIED_LOHNER_FLOWPIPE_TUBE_SAFE" || !repCert.GateSafe {
		t.Fatalf("expected CERTIFIED_LOHNER_FLOWPIPE_TUBE_SAFE, got %s (%s)", repCert.Verdict, repCert.Diagnostic)
	}
	if !repCert.AllPicardStepsEnclosed || repCert.WrappingSuppressionRatio <= 1.1 {
		t.Fatalf("expected Picard enclosures & Lohner QR wrapping suppression > 1.1x: %+v", repCert)
	}

	repWarn, err := VerifyIntervalODEFlowpipe(PresetIntervalODESpec("high_burst_thermal_enclosure_graze_warn", "test-ode-warn"))
	if err != nil {
		t.Fatalf("warn VerifyIntervalODEFlowpipe failed: %v", err)
	}
	if repWarn.Verdict != "WARN_TRANSIENT_THERMAL_ENCLOSURE_GRAZE" || !repWarn.GateSafe {
		t.Fatalf("expected WARN_TRANSIENT_THERMAL_ENCLOSURE_GRAZE, got %s (%s)", repWarn.Verdict, repWarn.Diagnostic)
	}

	repBad, err := VerifyIntervalODEFlowpipe(PresetIntervalODESpec("leakage_runaway_flowpipe_guard_breach", "test-ode-bad"))
	if err != nil {
		t.Fatalf("breach VerifyIntervalODEFlowpipe failed: %v", err)
	}
	if repBad.Verdict != "VIOLATED_INTERVAL_FLOWPIPE_GUARD_BREACH" || repBad.GateSafe {
		t.Fatalf("expected VIOLATED_INTERVAL_FLOWPIPE_GUARD_BREACH & !GateSafe, got %s (%s)", repBad.Verdict, repBad.Diagnostic)
	}

	for _, rep := range []*IntervalODEReport{repCert, repWarn, repBad} {
		if _, jErr := json.Marshal(rep); jErr != nil {
			t.Fatalf("json.Marshal failed for %s: %v", rep.Preset, jErr)
		}
	}
}
