package main

import "testing"

func TestWaveletShowcase(t *testing.T) {
	maxErr, dist, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase: %v", err)
	}
	if maxErr > 1e-11 || dist > 2 {
		t.Fatalf("unexpected maxErr=%e dist=%d", maxErr, dist)
	}
}
