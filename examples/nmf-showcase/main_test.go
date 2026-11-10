package main

import "testing"

func TestNMFShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase error: %v", err)
	}
	if !res.NonNegativityVerified || !res.MonotonicDescentVerified || !res.KKTComplementarySlacknessVerified {
		t.Fatalf("expected NMF Lee-Seung and KKT invariants verified, got %+v", res)
	}
}
