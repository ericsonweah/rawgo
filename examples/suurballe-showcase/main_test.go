package main

import "testing"

func TestSuurballeShowcase(t *testing.T) {
	res, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	if !res.FoundPair || !res.DisjointnessVerified || !res.MengerOrOptimalityVerified || res.TotalCost >= res.GreedyDeletionTotalCost {
		t.Fatalf("expected optimal uncrossed Suurballe pair beating greedy trap, got %+v", res)
	}
}
