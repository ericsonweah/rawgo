package main

import "testing"

func TestBeliefShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !res.ValidMassSum || !res.SubadditiveVerified || res.MostBetPHypothesis != "hardware_fault" {
		t.Fatalf("unexpected showcase result: %+v", res)
	}
}
