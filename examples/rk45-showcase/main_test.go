package main

import "testing"

func TestRK45Showcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !res.ButcherTableauOrder5Verified || !res.FSALPropertyVerified || !res.LocalTruncationBoundVerified || !res.DenseHermiteC1ContinuityVerified || !res.AnalyticalOrInvariantVerified || res.AnalyticalReferenceError > 1e-9 {
		t.Fatalf("unexpected rk45 showcase result: %+v", res)
	}
}
