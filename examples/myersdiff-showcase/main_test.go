package main

import "testing"

func TestMyersDiffShowcase(t *testing.T) {
	res, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	if !res.SESIdentity2LPlusDEqualsNMVerified || !res.MinimalEditDistanceVerified ||
		!res.LosslessBidirectionalPatchVerified || !res.UnifiedDiffRoundtripVerified {
		t.Fatalf("expected all Myers diff showcase certificates verified, got %+v", res)
	}
}
