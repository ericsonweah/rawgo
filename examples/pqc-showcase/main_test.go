package main

import "testing"

func TestRunDemo(t *testing.T) {
	prefix, ok, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if !ok || len(prefix) != 16 {
		t.Fatalf("unexpected pqc demo output: prefix=%q ok=%v", prefix, ok)
	}
}
