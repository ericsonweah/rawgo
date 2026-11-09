package main

import "testing"

func TestRunDemo(t *testing.T) {
	first, last, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if last >= first*0.2 {
		t.Fatalf("expected training loss to decrease: first=%v last=%v", first, last)
	}
}
