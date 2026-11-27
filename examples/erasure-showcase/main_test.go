package main

import "testing"

func TestErasureShowcase(t *testing.T) {
	res, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if res["exact_match"] != true {
		t.Fatalf("expected exact_match=true, got %+v", res)
	}
}
