package main

import "testing"

func TestBuchiShowcase(t *testing.T) {
	s, err := buildSummary()
	if err != nil {
		t.Fatalf("buildSummary failed: %v", err)
	}
	if s["all_specs_hold"] != true || s["all_counterexamples_verified"] != true {
		t.Fatalf("unexpected buchi showcase summary: %+v", s)
	}
}
