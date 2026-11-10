package main

import "testing"

func TestSinkhornShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !res.RowColMarginalsVerified || !res.StrongDualityGapVerified || !res.BarycenterNormalizedVerified {
		t.Fatalf("unexpected showcase result: %+v", res)
	}
}
