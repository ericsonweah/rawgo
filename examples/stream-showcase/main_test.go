package main

import "testing"

func TestStreamShowcase(t *testing.T) {
	n, gen, err := runStreamShowcase()
	if err != nil {
		t.Fatalf("runStreamShowcase: %v", err)
	}
	if n != 6 || gen == 0 {
		t.Fatalf("expected 6 records and generation > 0, got n=%d gen=%d", n, gen)
	}
}
