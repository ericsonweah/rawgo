package main

import "testing"

func TestADMMShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !res.PrimalDualResidualConverged || !res.SubdifferentialKKTVerified || res.NonZeroSupportCount != 2 {
		t.Fatalf("unexpected showcase result: %+v", res)
	}
}
