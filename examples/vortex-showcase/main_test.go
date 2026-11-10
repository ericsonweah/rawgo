package main

import "testing"

func TestVortexShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !res.KelvinCirculationVerified || !res.LinearImpulseConserved || !res.AngularImpulseConserved || !res.HamiltonianEnergyConserved {
		t.Fatalf("unexpected showcase result: %+v", res)
	}
}
