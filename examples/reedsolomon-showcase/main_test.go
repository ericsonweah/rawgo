package main

import "testing"

func TestReedSolomonShowcase(t *testing.T) {
	if err := runShowcase(); err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
}
