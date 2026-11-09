package main

import "testing"

func TestSimShowcase(t *testing.T) {
	res, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if res["simulation"] == nil || res["erlang_c"] == nil {
		t.Fatalf("unexpected showcase output: %+v", res)
	}
}
