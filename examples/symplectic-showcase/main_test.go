package main

import "testing"

func TestSymplecticShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !res.OrderConditionsVerified || !res.SymplecticityVerified || !res.LiouvilleVolumeVerified || !res.TimeReversibilityVerified || !res.ShadowEnergyVerified {
		t.Fatalf("unexpected symplectic showcase result: %+v", res)
	}
}
