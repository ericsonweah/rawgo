package main

import (
	"strings"
	"testing"
)

func TestWAFShowcase(t *testing.T) {
	out, err := RunShowcase()
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}
	if !strings.Contains(out, "sqli=BLOCK") || !strings.Contains(out, "bpf=BLOCK") {
		t.Fatalf("unexpected showcase output: %s", out)
	}
}
