package main

import "testing"

func TestLyndonShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !res.ChenFoxLyndonUniqueVerified || !res.BoothDuvalRotationVerified || !res.ZArrayExactLCPVerified || !res.PatternMatchesExactVerified {
		t.Fatalf("certificates failed: %+v", res)
	}
}
