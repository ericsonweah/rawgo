package aumanncep

import (
	"encoding/json"
	"testing"
)

func TestAumannCorrelatedEquilibriumAllRegimes(t *testing.T) {
	repCert, err := CoordinateAumannEquilibrium(PresetAumannCEPSpec("certified_welfare_optimal_correlated_eq", "test-cep-cert"))
	if err != nil {
		t.Fatalf("certified CoordinateAumannEquilibrium failed: %v", err)
	}
	if repCert.Verdict != "CERTIFIED_AUMANN_CORRELATED_OBEDIENT" || !repCert.GateHealthy {
		t.Fatalf("expected CERTIFIED_AUMANN_CORRELATED_OBEDIENT, got %s (%s)", repCert.Verdict, repCert.Diagnostic)
	}
	if !repCert.AllObedienceConstraintsHeld || repCert.MediationGainMS <= 0.5 {
		t.Fatalf("expected obedience & positive mediation gain over selfish Nash: %+v", repCert)
	}

	repWarn, err := CoordinateAumannEquilibrium(PresetAumannCEPSpec("tight_selfish_temptation_boundary_warn", "test-cep-warn"))
	if err != nil {
		t.Fatalf("warn CoordinateAumannEquilibrium failed: %v", err)
	}
	if repWarn.Verdict != "WARN_BINDING_OBEDIENCE_NEAR_SLA_CAP" || !repWarn.GateHealthy {
		t.Fatalf("expected WARN_BINDING_OBEDIENCE_NEAR_SLA_CAP, got %s (%s)", repWarn.Verdict, repWarn.Diagnostic)
	}

	repBad, err := CoordinateAumannEquilibrium(PresetAumannCEPSpec("braess_overload_unmediated_sla_breach", "test-cep-bad"))
	if err != nil {
		t.Fatalf("breach CoordinateAumannEquilibrium failed: %v", err)
	}
	if repBad.Verdict != "VIOLATED_CORRELATED_EQUILIBRIUM_SLA_BREACH" || repBad.GateHealthy {
		t.Fatalf("expected VIOLATED_CORRELATED_EQUILIBRIUM_SLA_BREACH & !GateHealthy, got %s (%s)", repBad.Verdict, repBad.Diagnostic)
	}

	for _, rep := range []*AumannCEPReport{repCert, repWarn, repBad} {
		if _, jErr := json.Marshal(rep); jErr != nil {
			t.Fatalf("json.Marshal failed for %s: %v", rep.Preset, jErr)
		}
	}
}
