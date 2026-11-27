package main

import "testing"

func TestWaveEqShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !res.CFLStable || res.RelativeEnergyDrift > 1e-10 || res.StandingWaveL2Err > 0.01 {
		t.Fatalf("unexpected showcase result: %+v", res)
	}
}
