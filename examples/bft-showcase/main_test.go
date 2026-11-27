package main

import "testing"

func TestBFTShowcase(t *testing.T) {
	res, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if res["finalized_count"] != 1 {
		t.Fatalf("expected finalized_count=1, got %+v", res)
	}
}
