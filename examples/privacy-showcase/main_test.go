package main

import "testing"

func TestRunDemo(t *testing.T) {
	out, parts, remEps, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if out != 3 || parts != 2 || remEps <= 0 {
		t.Fatalf("unexpected privacy demo result: out=%d parts=%d remEps=%f", out, parts, remEps)
	}
}
