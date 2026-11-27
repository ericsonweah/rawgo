package sncbounds

import (
	"encoding/json"
	"testing"
)

func TestCertifySNCMGFBoundsPresets(t *testing.T) {
	cert, err := CertifySNCMGFBounds(PresetSNCSpec("certified_subgaussian_mgf_sla_envelope", "snc-cert"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if cert.Verdict != VerdictCertifiedSNCMGFDelay || !cert.GateHealthy || !cert.SLABoundSatisfied {
		t.Fatalf("expected %s healthy, got %s (eps=%.3e diag=%s)",
			VerdictCertifiedSNCMGFDelay, cert.Verdict, cert.CertifiedDelayBoundEps, cert.Diagnostic)
	}
	if _, jErr := json.Marshal(cert); jErr != nil {
		t.Fatalf("json.Marshal(cert): %v", jErr)
	}

	tight, err := CertifySNCMGFBounds(PresetSNCSpec("tight_theta_microburst_cone_warning", "snc-tight"))
	if err != nil {
		t.Fatalf("tight preset failed: %v", err)
	}
	if tight.Verdict != VerdictWarnTightThetaCone || !tight.GateHealthy || !tight.StabilityConeNonEmpty {
		t.Fatalf("expected %s warn-healthy, got %s (eps=%.4e diag=%s)",
			VerdictWarnTightThetaCone, tight.Verdict, tight.CertifiedDelayBoundEps, tight.Diagnostic)
	}
	if _, jErr := json.Marshal(tight); jErr != nil {
		t.Fatalf("json.Marshal(tight): %v", jErr)
	}

	viol, err := CertifySNCMGFBounds(PresetSNCSpec("super_service_burst_cone_collapse", "snc-viol"))
	if err != nil {
		t.Fatalf("collapse preset failed: %v", err)
	}
	if viol.Verdict != VerdictViolatedSuperServiceBurst || viol.GateHealthy || viol.StabilityConeNonEmpty {
		t.Fatalf("expected %s rejected, got %s (diag=%s)",
			VerdictViolatedSuperServiceBurst, viol.Verdict, viol.Diagnostic)
	}
	if _, jErr := json.Marshal(viol); jErr != nil {
		t.Fatalf("json.Marshal(viol): %v", jErr)
	}
}
