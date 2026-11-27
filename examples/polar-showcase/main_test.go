package main

import "testing"

func TestBuildSummary(t *testing.T) {
	res, err := BuildSummary()
	if err != nil {
		t.Fatalf("BuildSummary failed: %v", err)
	}
	if res.SCDecodedOK || !res.CASCLDecodedOK || !res.CASCLCRCPassed ||
		!res.PolarizationConservationVerified || !res.PathMetricExactLikelihoodVerified || !res.MatchesMaximumLikelihoodVerified {
		t.Fatalf("unexpected polar showcase summary: %+v", res)
	}
}
