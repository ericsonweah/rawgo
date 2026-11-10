package main

import "testing"

func TestRPCAShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if res.RecoveredRank != 1 || res.SparseSupportSize != 4 || !res.PrimalFeasibilityVerified || !res.KKTSubdifferentialVerified || !res.StrongDualityCertificateVerified {
		t.Fatalf("unexpected rpca showcase result: %+v", res)
	}
}
