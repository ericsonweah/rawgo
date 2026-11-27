package main

import "testing"

func TestGlushkovShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if res.NumPositions != 5 || res.NumNFAStates != 6 || !res.EpsilonFreeVerified || !res.HomogeneousIncomingVerified || !res.SubsetDeterminizationEquivalenceVerified {
		t.Fatalf("unexpected glushkov showcase result: %+v", res)
	}
}
