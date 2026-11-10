package main

import "testing"

func TestICAShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !res.WhitenedCovarianceIdentity || res.MeanMatchedCorrelation < 0.97 {
		t.Fatalf("unexpected showcase result: %+v", res)
	}
}
