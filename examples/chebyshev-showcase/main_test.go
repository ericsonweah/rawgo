package main

import "testing"

func TestChebyshevShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !res.NullspaceZeroRowSumVerified || !res.QuadratureExactnessVerified || !res.BarycentricConsistencyVerified || !res.SpectralExponentialDecayVerified {
		t.Fatalf("expected all Chebyshev spectral certificates verified, got %+v", res)
	}
}
