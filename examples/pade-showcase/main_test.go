package main

import "testing"

func TestBuildSummary(t *testing.T) {
	res, err := BuildSummary()
	if err != nil {
		t.Fatalf("BuildSummary failed: %v", err)
	}
	if !res.InverseIdentityVerified || !res.LiouvilleJacobiVerified || !res.SemigroupIdentityVerified || !res.Phi1LinearODESolvedVerified {
		t.Fatalf("expected all matrix exponential & phi_1 certificates, got %+v", res)
	}
	if res.Rational == nil || !res.Rational.OrderAccuracyVerified || !res.Rational.BeatsTaylorVerified {
		t.Fatalf("expected [4/4] Pade analytic continuation certificate, got %+v", res.Rational)
	}
}
