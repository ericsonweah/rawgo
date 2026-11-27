package main

import "testing"

func TestTSDBShowcase(t *testing.T) {
	out, err := RunShowcase()
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}
	if out != "series=1 rate=12.0" {
		t.Fatalf("unexpected showcase output: %q", out)
	}
}
