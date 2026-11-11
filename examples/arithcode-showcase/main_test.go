package main

import "testing"

func TestArithCodeShowcase(t *testing.T) {
	summary, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	if summary["lossless_roundtrip_verified"] != true || summary["sub_bit_per_symbol_verified"] != true || summary["shannon_bound_verified"] != true {
		t.Fatalf("expected all arithmetic coding certificates verified, got %+v", summary)
	}
}
