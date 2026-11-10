package main

import "testing"

func TestBaumWelchShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !res.MonotonicAscentVerified || !res.StochasticMatricesVerified || res.LogLikelihoodImprovement <= 0 {
		t.Fatalf("unexpected showcase result: %+v", res)
	}
}
