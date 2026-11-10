package main

import "testing"

func TestSPHShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase error: %v", err)
	}
	if !res.TotalMassConserved || !res.KernelNormalizedVerified || !res.PairwiseForceAntisymmetryVerified || !res.ParticlesWithinDomainVerified {
		t.Fatalf("expected SPH conservation & kernel invariants verified, got %+v", res)
	}
}
