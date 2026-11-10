package main

import "testing"

func TestFrankWolfeShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !res.DomainFeasibilityVerified || !res.JaggiDualityGapVerified || res.FrankWolfeGap > 1e-10 {
		t.Fatalf("unexpected frankwolfe showcase result: %+v", res)
	}
}
