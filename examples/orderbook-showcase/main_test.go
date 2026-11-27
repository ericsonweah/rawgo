package main

import "testing"

func TestOrderBookShowcase(t *testing.T) {
	if err := runShowcase(); err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
}
