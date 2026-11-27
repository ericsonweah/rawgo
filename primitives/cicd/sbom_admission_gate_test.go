package cicd

import "testing"

func TestSupplyChainAdmissionGateInCICD(t *testing.T) {
	gate := NewSupplyChainAdmissionGate()
	rec := gate.RecordAdmission("release-pipeline", "rel-0.1.0-r1.49", "https://rawgo.local/builders/sovereign-01", 125, true, true)
	if !rec.Admitted || rec.ComponentCount != 125 {
		t.Fatalf("expected admitted release, got %+v", rec)
	}
	rejected := gate.RecordAdmission("release-pipeline", "rel-bad", "https://rawgo.local/builders/sovereign-01", 125, false, true)
	if rejected.Admitted {
		t.Fatalf("expected non-compliant SBOM to be rejected, got %+v", rejected)
	}
	if len(gate.Records()) != 2 {
		t.Fatalf("expected 2 gate records, got %d", len(gate.Records()))
	}
}
