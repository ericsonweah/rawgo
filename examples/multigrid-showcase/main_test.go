package main

import "testing"

func TestMultigridShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if res.AverageConvergenceFactor >= 0.18 || res.ManufacturedL2Error > 0.002 {
		t.Fatalf("unexpected showcase result: %+v", res)
	}
}
