package pontryagin

import (
	"encoding/json"
	"testing"
)

func TestPontryaginPMPAllRegimes(t *testing.T) {
	repCert, err := SynthesizePontryaginAutoscaler(PresetPontryaginSpec("certified_pontryagin_prewarm_tpbvp", "test-pmp-cert"))
	if err != nil {
		t.Fatalf("certified SynthesizePontryaginAutoscaler failed: %v", err)
	}
	if repCert.Verdict != "CERTIFIED_PONTRYAGIN_HAMILTONIAN_OPTIMAL" || !repCert.GateSafe {
		t.Fatalf("expected CERTIFIED_PONTRYAGIN_HAMILTONIAN_OPTIMAL, got %s (%s)", repCert.Verdict, repCert.Diagnostic)
	}
	if !repCert.PontryaginMinimumVerified || !repCert.TransversalityVerified || repCert.CostReductionPct <= 5.0 {
		t.Fatalf("expected PMP optimality, transversality, and cost savings vs Bang-Bang: %+v", repCert)
	}

	repWarn, err := SynthesizePontryaginAutoscaler(PresetPontryaginSpec("saturated_control_clamp_graze_warn", "test-pmp-warn"))
	if err != nil {
		t.Fatalf("warn SynthesizePontryaginAutoscaler failed: %v", err)
	}
	if repWarn.Verdict != "WARN_PONTRYAGIN_ACTUATOR_SATURATION_ARC" || !repWarn.GateSafe {
		t.Fatalf("expected WARN_PONTRYAGIN_ACTUATOR_SATURATION_ARC, got %s (%s)", repWarn.Verdict, repWarn.Diagnostic)
	}

	repBad, err := SynthesizePontryaginAutoscaler(PresetPontryaginSpec("uncontrollable_surge_queue_sla_breach", "test-pmp-bad"))
	if err != nil {
		t.Fatalf("breach SynthesizePontryaginAutoscaler failed: %v", err)
	}
	if repBad.Verdict != "VIOLATED_PONTRYAGIN_QUEUE_SLA_CEILING" || repBad.GateSafe {
		t.Fatalf("expected VIOLATED_PONTRYAGIN_QUEUE_SLA_CEILING & !GateSafe, got %s (%s)", repBad.Verdict, repBad.Diagnostic)
	}

	for _, rep := range []*PontryaginReport{repCert, repWarn, repBad} {
		if _, jErr := json.Marshal(rep); jErr != nil {
			t.Fatalf("json.Marshal failed for %s: %v", rep.Preset, jErr)
		}
	}
}
