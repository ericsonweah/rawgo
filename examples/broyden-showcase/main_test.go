package main

import "testing"

func TestBuildSummary(t *testing.T) {
	sum, err := BuildSummary()
	if err != nil {
		t.Fatalf("BuildSummary: %v", err)
	}
	if !sum.SecantAndCertsPassed || sum.GoodBroydenResidual > 1e-11 || sum.AndersonResidual > 1e-11 {
		t.Fatalf("unexpected broyden showcase summary: %+v", sum)
	}
}
