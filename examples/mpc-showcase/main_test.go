package main

import "testing"

func TestMPCShowcase(t *testing.T) {
	res, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if res["verified"] != true {
		t.Fatalf("expected verified=true, got %+v", res)
	}
}
