package main

import "testing"

func TestBiCGSTABShowcase(t *testing.T) {
	res, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	if !res.ZeroFillSparsityVerified || !res.LocalMROrConjugacyVerified ||
		!res.PreconditionerAccelerationVerified || !res.LinearSystemConvergedVerified {
		t.Fatalf("expected all BiCGSTAB certificates verified, got %+v", res)
	}
}
