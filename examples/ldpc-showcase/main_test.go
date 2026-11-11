package main

import "testing"

func TestLDPCShowcase(t *testing.T) {
	s, err := buildSummary()
	if err != nil {
		t.Fatalf("buildSummary failed: %v", err)
	}
	if s["generator_orthogonality_verified"] != true || s["zero_syndrome_verified"] != true || s["ml_coset_agreement_verified"] != true {
		t.Fatalf("unexpected ldpc showcase summary: %+v", s)
	}
}
