package main

import "testing"

func TestDMDShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if res.TruncationRank != 2 || !res.SpectralInvariantsValid || res.RelativeReconstructionL2 > 1e-10 {
		t.Fatalf("unexpected showcase result: %+v", res)
	}
}
