package main

import "testing"

func TestLBFGSShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !res.Converged || !res.SecantCurvatureVerified || !res.StrongWolfeVerified || !res.KKTStationarityVerified {
		t.Fatalf("expected all L-BFGS certificates verified, got %+v", res)
	}
}
