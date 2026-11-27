package main

import "testing"

func TestEikonalShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase error: %v", err)
	}
	if !res.CausalityMonotonicityVerified || !res.UpwindEikonalResidualVerified || !res.GeodesicMonotoneDescentVerified {
		t.Fatalf("expected Eikonal Fast Marching invariants verified, got %+v", res)
	}
}
