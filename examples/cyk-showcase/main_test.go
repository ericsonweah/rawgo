package main

import "testing"

func TestCYKShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase error: %v", err)
	}
	if !res.Recognized || res.ParseTreeCount != 2 {
		t.Fatalf("expected 2 recognized parse trees, got recognized=%v count=%d", res.Recognized, res.ParseTreeCount)
	}
	if !res.ViterbiLeqInsideVerified || !res.InsideMatchesTreeSumVerified || !res.OutsideSpanInvariantVerified {
		t.Fatalf("expected CYK PCFG probability invariants verified, got %+v", res)
	}
}
