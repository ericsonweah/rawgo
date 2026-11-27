package viterbihmm

import (
	"encoding/json"
	"testing"
)

func TestViterbiHMMAllRegimes(t *testing.T) {
	repCert, err := DecodeViterbiHMM(PresetViterbiHMMSpec("certified_nominal_transient_jitter_filtered", "test-vhm-cert"))
	if err != nil {
		t.Fatalf("certified DecodeViterbiHMM failed: %v", err)
	}
	if repCert.Verdict != "CERTIFIED_VITERBI_REGIME_NOMINAL" || !repCert.GateHealthy {
		t.Fatalf("expected CERTIFIED_VITERBI_REGIME_NOMINAL, got %s (%s)", repCert.Verdict, repCert.Diagnostic)
	}
	if !repCert.NormalizationExactVerified || !repCert.MAPDominanceVerified || repCert.NaiveMemorylessFalseAlarms < 2 {
		t.Fatalf("expected exact normalization, MAP dominance, and transient jitter filtering: %+v", repCert)
	}

	repWarn, err := DecodeViterbiHMM(PresetViterbiHMMSpec("incipient_gc_io_precursor_drift_warn", "test-vhm-warn"))
	if err != nil {
		t.Fatalf("warn DecodeViterbiHMM failed: %v", err)
	}
	if repWarn.Verdict != "WARN_LATENT_DEGRADATION_PRECURSOR_SHIFT" || !repWarn.GateHealthy {
		t.Fatalf("expected WARN_LATENT_DEGRADATION_PRECURSOR_SHIFT, got %s (%s)", repWarn.Verdict, repWarn.Diagnostic)
	}

	repBad, err := DecodeViterbiHMM(PresetViterbiHMMSpec("hidden_cascading_brownout_regime_breach", "test-vhm-bad"))
	if err != nil {
		t.Fatalf("breach DecodeViterbiHMM failed: %v", err)
	}
	if repBad.Verdict != "VIOLATED_VITERBI_CASCADING_BROWNOUT" || repBad.GateHealthy {
		t.Fatalf("expected VIOLATED_VITERBI_CASCADING_BROWNOUT & !GateHealthy, got %s (%s)", repBad.Verdict, repBad.Diagnostic)
	}

	for _, rep := range []*ViterbiHMMReport{repCert, repWarn, repBad} {
		if _, jErr := json.Marshal(rep); jErr != nil {
			t.Fatalf("json.Marshal failed for %s: %v", rep.Preset, jErr)
		}
	}
}
