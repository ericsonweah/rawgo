package main

import "testing"

func TestBDDShowcase(t *testing.T) {
	equiv, models, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase: %v", err)
	}
	if !equiv || models != 4 {
		t.Fatalf("unexpected equiv=%v models=%d", equiv, models)
	}
}
