package main

import "testing"

func TestAuctionShowcase(t *testing.T) {
	out, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	if out.OptimalSocialWelfare != 130 || out.TotalVCGRevenue != 90 || !out.IndividuallyRational {
		t.Fatalf("unexpected VCG outcome: %+v", out)
	}
}
