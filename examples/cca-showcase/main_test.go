package main

import "testing"

func TestCCAShowcase(t *testing.T) {
	res, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if !res.WithinViewOrthogonalVerified || !res.CrossViewCorrelationVerified || res.CanonicalCorrelations[0] < 0.95 {
		t.Fatalf("unexpected CCA showcase result: %+v", res)
	}
}
