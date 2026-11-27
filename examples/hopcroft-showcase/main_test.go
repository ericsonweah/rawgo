package main

import "testing"

func TestHopcroftShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if res.MinimizedNumStates != 3 || !res.PairwiseDistinguishableVerified || !res.LanguageEquivalenceVerified {
		t.Fatalf("unexpected showcase result: %+v", res)
	}
}
