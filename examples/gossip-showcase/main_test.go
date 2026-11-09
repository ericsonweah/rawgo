package main

import "testing"

func TestGossipShowcase(t *testing.T) {
	phi, inc, conv := runShowcase()
	if phi < 8.0 || inc != 2 || !conv {
		t.Fatalf("unexpected phi=%f inc=%d conv=%v", phi, inc, conv)
	}
}
