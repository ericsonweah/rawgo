package main

import "testing"

func TestAutomataShowcase(t *testing.T) {
	mCount, distinct, lcs := runShowcase()
	if mCount != 4 || distinct != 9 || lcs != "a-zero-dependency-" {
		t.Fatalf("unexpected mCount=%d distinct=%d lcs=%q", mCount, distinct, lcs)
	}
}
