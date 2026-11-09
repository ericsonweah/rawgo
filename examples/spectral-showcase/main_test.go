package main

import "testing"

func TestSpectralShowcase(t *testing.T) {
	if err := runShowcase(); err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
}
