package main

import "testing"

func TestChristofidesShowcase(t *testing.T) {
	res, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if !res.MetricTriangleInequality || !res.ThreeHalvesBoundVerified || !res.ValidHamiltonianPermutation {
		t.Fatalf("unexpected Christofides showcase result: %+v", res)
	}
}
