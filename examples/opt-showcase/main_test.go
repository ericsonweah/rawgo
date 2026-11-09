package main

import (
	"math"
	"testing"
)

func TestOptShowcase(t *testing.T) {
	totalCost, weights, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase: %v", err)
	}
	if math.Abs(totalCost-275.0) > 1e-6 || math.Abs(weights[0]-0.7) > 1e-4 {
		t.Fatalf("unexpected totalCost=%f weights=%v", totalCost, weights)
	}
}
