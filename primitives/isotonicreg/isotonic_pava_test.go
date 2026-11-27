package isotonicreg

import (
	"encoding/json"
	"testing"
)

func TestIsotonicPAVAAllRegimes(t *testing.T) {
	repCert, err := CalibrateIsotonicPAVA(PresetIsotonicRegSpec("certified_pava_monotone_calibrated_safe", "test-iso-cert"))
	if err != nil {
		t.Fatalf("certified CalibrateIsotonicPAVA failed: %v", err)
	}
	if repCert.Verdict != "CERTIFIED_ISOTONIC_PAVA_CALIBRATED" || !repCert.GateHealthy {
		t.Fatalf("expected CERTIFIED_ISOTONIC_PAVA_CALIBRATED, got %s (%s)", repCert.Verdict, repCert.Diagnostic)
	}
	if !repCert.IsotonicKKTVerified || repCert.AdjacentViolationsMerged < 2 {
		t.Fatalf("expected Moreau KKT verification and >=2 PAVA merges: %+v", repCert)
	}

	repWarn, err := CalibrateIsotonicPAVA(PresetIsotonicRegSpec("steep_tail_bin_escalation_near_cap_warn", "test-iso-warn"))
	if err != nil {
		t.Fatalf("warn CalibrateIsotonicPAVA failed: %v", err)
	}
	if repWarn.Verdict != "WARN_ISOTONIC_TAIL_RISK_NEAR_THRESHOLD" || !repWarn.GateHealthy {
		t.Fatalf("expected WARN_ISOTONIC_TAIL_RISK_NEAR_THRESHOLD, got %s (%s)", repWarn.Verdict, repWarn.Diagnostic)
	}

	repBad, err := CalibrateIsotonicPAVA(PresetIsotonicRegSpec("severe_high_load_incident_regime_breach", "test-iso-bad"))
	if err != nil {
		t.Fatalf("breach CalibrateIsotonicPAVA failed: %v", err)
	}
	if repBad.Verdict != "VIOLATED_ISOTONIC_INCIDENT_PROB_CEILING" || repBad.GateHealthy {
		t.Fatalf("expected VIOLATED_ISOTONIC_INCIDENT_PROB_CEILING & !GateHealthy, got %s (%s)", repBad.Verdict, repBad.Diagnostic)
	}

	for _, rep := range []*IsotonicRegReport{repCert, repWarn, repBad} {
		if _, jErr := json.Marshal(rep); jErr != nil {
			t.Fatalf("json.Marshal failed for %s: %v", rep.Preset, jErr)
		}
	}
}
