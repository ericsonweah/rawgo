package main

import "testing"

func TestRunDemo(t *testing.T) {
	b1, b2, n, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if b1 != 900 || b2 != 450 || n != 3 {
		t.Fatalf("unexpected formula showcase output: b1=%v b2=%v n=%d", b1, b2, n)
	}
}
