package main

import (
	"strings"
	"testing"
)

func TestObserveShowcase(t *testing.T) {
	out, err := runObserveShowcase()
	if err != nil {
		t.Fatalf("runObserveShowcase: %v", err)
	}
	if !strings.Contains(out, "ringEvicted=16") || !strings.Contains(out, "livez=200 readyz=503") {
		t.Fatalf("unexpected observe showcase output: %s", out)
	}
}
