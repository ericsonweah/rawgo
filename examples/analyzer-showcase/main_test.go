package main

import "testing"

func TestRunDemo(t *testing.T) {
	diags, repls, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if diags != 1 || repls != 1 {
		t.Fatalf("expected 1 diagnostic and 1 replacement, got diags=%d repls=%d", diags, repls)
	}
}
