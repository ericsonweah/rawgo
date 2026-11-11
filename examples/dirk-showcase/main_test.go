package main

import "testing"

func TestDIRKShowcase(t *testing.T) {
	out, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !out.RobertsonSDIRK4.TableauOrderVerified || !out.RobertsonSDIRK4.LStabilityVerified || !out.RobertsonSDIRK4.SharedStageLUVerified || !out.RobertsonSDIRK4.TargetAccuracyVerified {
		t.Fatalf("Robertson SDIRK4 showcase failed: %+v", out.RobertsonSDIRK4)
	}
	if !out.ProtheroRobinsonESDIRK32.TableauOrderVerified || !out.ProtheroRobinsonESDIRK32.LStabilityVerified || !out.ProtheroRobinsonESDIRK32.TargetAccuracyVerified {
		t.Fatalf("Prothero-Robinson ESDIRK32 showcase failed: %+v", out.ProtheroRobinsonESDIRK32)
	}
}
