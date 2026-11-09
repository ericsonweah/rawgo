package main

import (
	"strings"
	"testing"
)

func TestDeployShowcase(t *testing.T) {
	out, err := RunShowcase()
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}
	if !strings.Contains(out, "phase=PROMOTED") || !strings.Contains(out, "canary_weight=100") {
		t.Fatalf("unexpected showcase output: %s", out)
	}
}
