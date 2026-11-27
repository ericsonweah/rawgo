package main

import "testing"

func TestDatalogShowcase(t *testing.T) {
	res, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if res["target_count"] != 3 {
		t.Fatalf("expected target_count=3, got %+v", res)
	}
}
