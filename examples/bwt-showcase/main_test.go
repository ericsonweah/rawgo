package main

import "testing"

func TestBWTShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !res.SAISOrderVerified || !res.LFBijectionVerified || !res.ExactLosslessInversionVerified || res.CompressionRatio >= 0.55 {
		t.Fatalf("unexpected bwt showcase result: %+v", res)
	}
}
