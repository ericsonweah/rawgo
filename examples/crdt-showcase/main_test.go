package main

import (
	"strings"
	"testing"
)

func TestCRDTShowcase(t *testing.T) {
	out, err := RunShowcase()
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}
	if !strings.Contains(out, "converged=true") || !strings.Contains(out, "views=50") {
		t.Fatalf("unexpected showcase output: %s", out)
	}
}
