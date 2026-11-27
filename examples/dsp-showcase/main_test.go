package main

import (
	"math"
	"testing"
)

func TestDSPShowcase(t *testing.T) {
	domFreq, vel, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase: %v", err)
	}
	if math.Abs(domFreq-12.0) > 1e-6 || math.Abs(vel-1.5) > 0.05 {
		t.Fatalf("unexpected domFreq=%f vel=%f", domFreq, vel)
	}
}
