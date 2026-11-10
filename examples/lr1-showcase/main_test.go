package main

import "testing"

func TestLR1Showcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase error: %v", err)
	}
	if !res.Accepted || !res.IsDeterministic || !res.LALRCompressionVerified || !res.TreeFrontierMatchesInputVerified {
		t.Fatalf("expected deterministic LR(1) parse and invariants verified, got %+v", res)
	}
}
