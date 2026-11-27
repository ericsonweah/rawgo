package main

import "testing"

func TestLyapunovShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !res.AsymptoticallyStable || !res.PositiveDefinite || !res.H2DualGramianIdentityValid {
		t.Fatalf("unexpected showcase result: %+v", res)
	}
}
