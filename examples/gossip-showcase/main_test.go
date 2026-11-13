package main

import "testing"

func TestGossipShowcase(t *testing.T) {
	phi, inc, conv := runShowcase()
	if phi < 5.0 || inc != 2 || !conv {
		t.Fatalf("unexpected gossip v0.2.0 showcase output: phi=%f inc=%d conv=%v", phi, inc, conv)
	}
}
