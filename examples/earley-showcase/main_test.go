package main

import "testing"

func TestEarleyShowcase(t *testing.T) {
	res, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if !res.Recognized || !res.Ambiguous || res.ParseTreeCount != 2 || !res.TreeYieldsVerified {
		t.Fatalf("unexpected Earley showcase result: %+v", res)
	}
}
