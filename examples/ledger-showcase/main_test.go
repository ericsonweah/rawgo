package main

import "testing"

func TestRunDemo(t *testing.T) {
	bal, ok, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if bal != 1500 || !ok {
		t.Fatalf("unexpected demo result: bal=%d ok=%v", bal, ok)
	}
}
