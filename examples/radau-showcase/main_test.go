package main

import "testing"

func TestRadauShowcase(t *testing.T) {
	res, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	if !res.TableauOrder5Verified || !res.LStabilityAndSplitVerified ||
		!res.StageNewtonConvergedVerified || !res.DAEOrAnalyticalTargetVerified {
		t.Fatalf("expected all Radau IIA showcase certificates verified, got %+v", res)
	}
}
