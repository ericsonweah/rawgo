package main

import "testing"

func TestPetriShowcase(t *testing.T) {
	res, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if res["deadlock_free"] != true || res["invariants_verified"] != true {
		t.Fatalf("expected deadlock_free=true and invariants_verified=true, got %+v", res)
	}
}
